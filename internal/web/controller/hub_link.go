package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec/nodepb"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/session"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"

	"github.com/gin-gonic/gin"
)

const hubLinkKey = "hub_link"

var errInvalidHubLink = errors.New("not a connected panel")

// setHubLink marks a request whose token belongs to a connected panel. A failed
// lookup refuses the request: served as an ordinary node token it would see everyone.
func (a *APIController) setHubLink(c *gin.Context, tokenID int) bool {
	link, err := a.hubService.LinkByToken(tokenID)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return false
	}
	if link != nil {
		c.Set(hubLinkKey, link)
	}
	return true
}

type hubLinkAPI struct {
	hubService     service.HubService
	inboundService service.InboundService
	serverService  *service.ServerService
	xrayService    service.XrayService
}

// hubLinkPassthrough are the routes whose ordinary answer holds no client data.
var hubLinkPassthrough = map[string]bool{
	"GET /server/status":    true,
	"GET /hosts/list":       true,
	"GET /inbounds/catalog": true,
}

func hubRefuse(c *gin.Context, status int, code, msg string) {
	if wantsProtobufResponse(c) {
		writeProtoEnvelope(c, status, &nodepb.Envelope{Success: false, Code: code, Msg: msg})
		c.Abort()
		return
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "code": code, "msg": msg})
}

// hubLinkGate answers a connected panel itself, so no ordinary handler can leak
// or overwrite another panel's clients. Unlisted routes are refused.
func (a *APIController) hubLinkGate(c *gin.Context) {
	value, ok := c.Get(hubLinkKey)
	if !ok {
		c.Next()
		return
	}
	link := value.(*model.HubLink)
	route := c.Request.Method + " " + relAPIPath(c.FullPath())
	c.Header(wirecodec.CapsHeader, wirecodec.HubLinkCaps)
	c.Header(wirecodec.HubEpochHeader, strconv.Itoa(link.Epoch))
	c.Header(wirecodec.HubLinkNameHeader, url.PathEscape(link.Name))
	if link.State != model.HubLinkActive && (link.State != model.HubLinkLeft || route != "POST /hub/join") {
		hubRefuse(c, http.StatusForbidden, wirecodec.HubDisconnectedCode, "this panel is disconnected from the hub")
		return
	}
	if err := a.hubService.Seen(link, c.GetHeader(wirecodec.MasterGuidHeader)); err != nil {
		if errors.Is(err, service.ErrHubCodeInUse) {
			hubRefuse(c, http.StatusForbidden, wirecodec.HubCodeInUseCode, err.Error())
			return
		}
		hubRefuse(c, http.StatusInternalServerError, "", "could not record the connection")
		return
	}
	if hubLinkPassthrough[route] {
		c.Next()
		return
	}
	api := &hubLinkAPI{serverService: &a.serverController.serverService}
	handler := api.handler(route)
	if handler == nil {
		if route == "GET /inbounds/trafficSnapshot" {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		hubRefuse(c, http.StatusForbidden, "", "a connected panel may not use this endpoint")
		return
	}
	handler(c, link)
	c.Abort()
}

type hubHandler func(*gin.Context, *model.HubLink)

func (h *hubLinkAPI) handler(route string) hubHandler {
	noop := func(c *gin.Context, _ *model.HubLink) { hubDone(c, nil) }
	return map[string]hubHandler{
		"GET /inbounds/list":                h.listInbounds,
		"POST /inbounds/add":                h.addInbound,
		"POST /inbounds/update/:id":         h.updateInbound,
		"POST /inbounds/del/:id":            h.delInbound,
		"POST /inbounds/:id/guardedRemark":  noop,
		"POST /inbounds/:id/subSortIndex":   noop,
		"POST /inbounds/:id/resetTraffic":   noop,
		"POST /inbounds/resetAllTraffics":   noop,
		"POST /server/restartXrayService":   noop,
		"POST /server/dropDepletedSessions": h.dropDepleted,
		"POST /inbounds/pushClientTraffics": h.pushClientTraffics,
		"POST /clients/add":                 h.addClient,
		"POST /clients/update":              h.updateClient,
		"POST /clients/update/:email":       h.updateClient,
		"POST /clients/del":                 h.deleteClient,
		"DELETE /clients/del":               h.deleteClient,
		"POST /clients/del/:email":          h.deleteClient,
		"POST /clients/:email/detach":       h.detachClient,
		"POST /clients/resetTraffic/:email": h.resetClient,
		"POST /clients/bulkResetTraffic":    h.bulkReset,
		"POST /clients/onlines":             h.onlines,
		"POST /clients/onlinesByGuid":       h.onlinesByGuid,
		"POST /clients/activeInbounds":      h.activeInbounds,
		"POST /clients/lastOnline":          h.lastOnline,
		"POST /clients/clientIpsByGuid":     h.clientIpsByGuid,
		"GET /server/clientIps":             h.getClientIps,
		"POST /server/clientIps":            h.setClientIps,
		"GET /server/descendants":           h.descendants,
		"POST /hub/leave":                   h.leave,
		"POST /hub/join":                    h.join,
		"GET /hub/refusals":                 h.refusals,
		"POST /hub/refusals/clear":          h.clearRefusals,
	}[route]
}

func hubFail(c *gin.Context, err error) {
	writeNodeMsgObj(c, I18nWeb(c, "somethingWentWrong"), nil, err, nil)
}

func hubDone(c *gin.Context, err error) {
	if err != nil {
		hubFail(c, err)
		return
	}
	writeNodeMsgObj(c, "", nil, nil, nil)
}

// changed finishes a write: the error if any, else the pages and core are told.
func (h *hubLinkAPI) changed(c *gin.Context, needRestart bool, err error) {
	if needRestart {
		h.xrayService.SetToNeedRestart()
	}
	websocket.BroadcastInvalidate(websocket.MessageTypeInbounds)
	notifyClientsChanged()
	hubDone(c, err)
}

// upserted answers a single client write; a refused client is never a plain success.
func (h *hubLinkAPI) upserted(c *gin.Context, needRestart bool, reason string, err error) {
	if err != nil || reason == "" {
		h.changed(c, needRestart, err)
		return
	}
	if needRestart {
		h.xrayService.SetToNeedRestart()
	}
	websocket.BroadcastInvalidate(websocket.MessageTypeInbounds)
	notifyClientsChanged()
	hubRefuse(c, http.StatusOK, wirecodec.HubNameTakenCode, reason)
}

func (h *hubLinkAPI) view(c *gin.Context, link *model.HubLink) (*service.HubView, bool) {
	view, err := h.hubService.View(link.Id)
	if err != nil {
		hubFail(c, err)
		return nil, false
	}
	return view, true
}

func writeHubInbound(c *gin.Context, view *service.HubView, inbound *model.Inbound) {
	own, err := view.Inbound(inbound)
	if err != nil {
		hubFail(c, err)
		return
	}
	writeNodeMsgObj(c, "", own, nil, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_Inbound{Inbound: runtime.InboundToProto(own)}}
	})
}

func (h *hubLinkAPI) listInbounds(c *gin.Context, link *model.HubLink) {
	view, ok := h.view(c, link)
	if !ok {
		return
	}
	inbounds, err := h.inboundService.GetInbounds(session.GetLoginUser(c).Id)
	if err == nil {
		inbounds, err = view.Inbounds(inbounds)
	}
	writeNodeObj(c, inbounds, err, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_Inbounds{Inbounds: runtime.InboundListToProto(inbounds)}}
	})
}

// addInbound succeeds only for an inbound the hub already has: the hub owns them.
func (h *hubLinkAPI) addInbound(c *gin.Context, link *model.HubLink) {
	pushed := &model.Inbound{}
	if !bindInboundConfig(c, pushed, true) {
		return
	}
	var stored []*model.Inbound
	if err := database.GetDB().Where("tag = ?", pushed.Tag).Limit(1).Find(&stored).Error; err != nil {
		hubFail(c, err)
		return
	}
	if len(stored) == 0 {
		writeInboundConfigFailure(c, true, errors.New("the hub does not allow connected panels to create inbounds"))
		return
	}
	if view, ok := h.view(c, link); ok {
		writeHubInbound(c, view, stored[0])
	}
}

// updateInbound ignores every setting of the pushed inbound except its clients.
func (h *hubLinkAPI) updateInbound(c *gin.Context, link *model.HubLink) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		writeInboundConfigFailure(c, true, wirecodec.InboundValidationFailed)
		return
	}
	pushed := &model.Inbound{Id: id}
	if !bindInboundConfig(c, pushed, true) {
		return
	}
	inbound, needRestart, err := h.hubService.ReplaceRoster(c.Request.Context(), link.Id, id, pushed.Settings)
	if needRestart {
		h.xrayService.SetToNeedRestart()
	}
	if err != nil {
		writeInboundConfigFailure(c, true, err)
		return
	}
	websocket.BroadcastInvalidate(websocket.MessageTypeInbounds)
	notifyClientsChanged()
	if view, ok := h.view(c, link); ok {
		writeHubInbound(c, view, inbound)
	}
}

func (h *hubLinkAPI) delInbound(c *gin.Context, link *model.HubLink) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		hubFail(c, err)
		return
	}
	_, needRestart, err := h.hubService.ReplaceRoster(c.Request.Context(), link.Id, id, `{"clients":[]}`)
	h.changed(c, needRestart, err)
}

func (h *hubLinkAPI) addClient(c *gin.Context, link *model.HubLink) {
	var payload service.ClientCreatePayload
	if isProtobufRequest(c) {
		var pbReq nodepb.ClientCreateRequest
		if err := readProtoBody(c, wirecodec.MaxDecodedConfigBytes, &pbReq, func(raw []byte) error {
			if err := nodepb.ValidatePackedInt64Count(raw, 2, 65536); err != nil {
				return err
			}
			return nodepb.ValidateClientRequestBounds(raw, nodepb.DefaultEnvelopeLimits.MaxMapValues)
		}); err != nil {
			hubFail(c, err)
			return
		}
		payload = clientCreateFromProto(&pbReq)
	} else if err := c.ShouldBindJSON(&payload); err != nil {
		hubFail(c, err)
		return
	}
	needRestart, reason, err := h.hubService.UpsertClient(c.Request.Context(), link.Id, payload.Client, "", payload.InboundIds)
	h.upserted(c, needRestart, reason, err)
}

func (h *hubLinkAPI) updateClient(c *gin.Context, link *model.HubLink) {
	email, ok := clientEmailParam(c)
	if !ok {
		return
	}
	var client model.Client
	if isProtobufRequest(c) {
		var pbReq nodepb.ClientUpdateRequest
		if err := readProtoBody(c, wirecodec.MaxDecodedConfigBytes, &pbReq, func(raw []byte) error {
			return nodepb.ValidateClientRequestBounds(raw, nodepb.DefaultEnvelopeLimits.MaxMapValues)
		}); err != nil {
			hubFail(c, err)
			return
		}
		client, _, _ = runtime.ClientFromProto(pbReq.Client)
	} else if err := c.ShouldBindJSON(&client); err != nil {
		hubFail(c, err)
		return
	}
	if strings.TrimSpace(client.Email) == "" {
		client.Email = email
	}
	needRestart, reason, err := h.hubService.UpsertClient(c.Request.Context(), link.Id, client, email, parseInboundIdsQuery(c.Query("inboundIds")))
	h.upserted(c, needRestart, reason, err)
}

func (h *hubLinkAPI) deleteClient(c *gin.Context, link *model.HubLink) {
	email, ok := clientEmailParam(c)
	if !ok {
		return
	}
	needRestart, err := h.hubService.RemoveClients(context.WithoutCancel(c.Request.Context()), link.Id, []string{email}, nil)
	h.changed(c, needRestart, err)
}

func (h *hubLinkAPI) detachClient(c *gin.Context, link *model.HubLink) {
	var body attachDetachBody
	if isProtobufRequest(c) {
		var pbReq nodepb.ClientDetachRequest
		if err := readProtoBody(c, maxSmallProtoBodyBytes, &pbReq, func(raw []byte) error {
			return nodepb.ValidatePackedInt64Count(raw, 1, 65536)
		}); err != nil {
			hubFail(c, err)
			return
		}
		body.InboundIds = runtime.Int64sToInts(pbReq.InboundIds)
	} else if err := c.ShouldBindJSON(&body); err != nil {
		hubFail(c, err)
		return
	}
	if len(body.InboundIds) == 0 {
		hubDone(c, nil)
		return
	}
	needRestart, err := h.hubService.RemoveClients(c.Request.Context(), link.Id, []string{c.Param("email")}, body.InboundIds)
	h.changed(c, needRestart, err)
}

func (h *hubLinkAPI) resetClient(c *gin.Context, link *model.HubLink) {
	needRestart, err := h.hubService.ResetTraffic(link.Id, []string{c.Param("email")})
	h.changed(c, needRestart, err)
}

func (h *hubLinkAPI) bulkReset(c *gin.Context, link *model.HubLink) {
	var req bulkResetRequest
	if isProtobufRequest(c) {
		var pbReq nodepb.BulkResetTrafficRequest
		if err := readProtoBody(c, wirecodec.MaxDecodedConfigBytes, &pbReq, func(raw []byte) error {
			return nodepb.ValidateRepeatedCount(raw, 1, 1<<20)
		}); err != nil {
			hubFail(c, err)
			return
		}
		req.Emails = pbReq.Emails
	} else if err := c.ShouldBindJSON(&req); err != nil {
		hubFail(c, err)
		return
	}
	needRestart, err := h.hubService.ResetTraffic(link.Id, req.Emails)
	h.changed(c, needRestart, err)
}

func (h *hubLinkAPI) dropDepleted(c *gin.Context, link *model.HubLink) {
	var payload struct {
		Emails []string `json:"emails"`
	}
	if isProtobufRequest(c) {
		var pbReq nodepb.DropDepletedSessionsRequest
		if err := readProtoBody(c, maxDepletionPayloadBytes, &pbReq, func(raw []byte) error {
			return nodepb.ValidateRepeatedCount(raw, 2, 1<<20)
		}); err != nil {
			hubFail(c, err)
			return
		}
		payload.Emails = pbReq.Emails
	} else {
		raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxDepletionPayloadBytes))
		if err == nil {
			err = json.Unmarshal(raw, &payload)
		}
		if err != nil {
			hubFail(c, err)
			return
		}
	}
	own, err := h.hubService.OwnEmails(link.Id, payload.Emails)
	if err == nil && len(own) > 0 {
		err = h.serverService.ConfirmDepletionCutoffContext(c.Request.Context(), own)
	}
	hubDone(c, err)
}

func (h *hubLinkAPI) pushClientTraffics(c *gin.Context, link *model.HubLink) {
	var masterGuid string
	var traffics []*xray.ClientTraffic
	if isProtobufRequest(c) {
		var pbReq nodepb.PushClientTrafficsRequest
		if err := readProtoBody(c, wirecodec.MaxDecodedConfigBytes, &pbReq, func(raw []byte) error {
			return nodepb.ValidateRepeatedCount(raw, 2, maxPushedClientTraffics)
		}); err != nil {
			hubFail(c, err)
			return
		}
		masterGuid = pbReq.MasterGuid
		for _, item := range pbReq.Traffics {
			traffic := runtime.ClientTrafficFromProto(item)
			traffics = append(traffics, &traffic)
		}
	} else {
		var req struct {
			MasterGuid string          `json:"masterGuid"`
			Traffics   json.RawMessage `json:"traffics"`
		}
		err := c.ShouldBindJSON(&req)
		if err == nil {
			traffics, err = json_util.DecodeCappedList[*xray.ClientTraffic](req.Traffics, maxPushedClientTraffics)
		}
		if err != nil {
			hubFail(c, err)
			return
		}
		masterGuid = req.MasterGuid
	}
	view, ok := h.view(c, link)
	if !ok {
		return
	}
	own := traffics[:0]
	for _, traffic := range traffics {
		if traffic != nil && view.Has(traffic.Email) {
			own = append(own, traffic)
		}
	}
	hubDone(c, h.inboundService.AcceptGlobalTraffic(masterGuid, own))
}

func writeHubStrings(c *gin.Context, data []string) {
	writeNodeObj(c, data, nil, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_StringList{StringList: runtime.StringListToProto(data)}}
	})
}

func writeHubStringMap(c *gin.Context, data map[string][]string, err error) {
	writeNodeObj(c, data, err, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_StringListMap{StringListMap: runtime.StringListMapToProto(data)}}
	})
}

func (h *hubLinkAPI) onlines(c *gin.Context, link *model.HubLink) {
	if view, ok := h.view(c, link); ok {
		writeHubStrings(c, view.Emails(h.inboundService.GetOnlineClients()))
	}
}

func (h *hubLinkAPI) onlinesByGuid(c *gin.Context, link *model.HubLink) {
	if view, ok := h.view(c, link); ok {
		writeHubStringMap(c, view.EmailsByGuid(h.inboundService.GetOnlineClientsByGuid()), nil)
	}
}

func (h *hubLinkAPI) activeInbounds(c *gin.Context, link *model.HubLink) {
	if view, ok := h.view(c, link); ok {
		data, err := view.ActiveInbounds(h.inboundService.GetActiveInboundsByGuid())
		writeHubStringMap(c, data, err)
	}
}

func (h *hubLinkAPI) lastOnline(c *gin.Context, link *model.HubLink) {
	view, ok := h.view(c, link)
	if !ok {
		return
	}
	all, err := h.inboundService.GetClientsLastOnline()
	data := service.HubOwnEntries(view, all)
	writeNodeObj(c, data, err, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_LastOnlineMap{LastOnlineMap: runtime.LastOnlineMapToProto(data)}}
	})
}

func (h *hubLinkAPI) clientIpsByGuid(c *gin.Context, link *model.HubLink) {
	view, ok := h.view(c, link)
	if !ok {
		return
	}
	data, err := h.inboundService.GetClientIpsByGuid()
	for guid, byEmail := range data {
		data[guid] = service.HubOwnEntries(view, byEmail)
	}
	writeNodeObj(c, data, err, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_ClientIpsByGuid{ClientIpsByGuid: runtime.ClientIPsByGuidToProto(data)}}
	})
}

func ownClientIps(view *service.HubView, rows []model.InboundClientIps) []model.InboundClientIps {
	own := []model.InboundClientIps{}
	for _, row := range rows {
		if view.Has(row.ClientEmail) {
			own = append(own, row)
		}
	}
	return own
}

func (h *hubLinkAPI) getClientIps(c *gin.Context, link *model.HubLink) {
	view, ok := h.view(c, link)
	if !ok {
		return
	}
	all, err := h.inboundService.GetAllInboundClientIps()
	data := ownClientIps(view, all)
	writeNodeObj(c, data, err, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_InboundClientIps{InboundClientIps: runtime.InboundClientIPsToProto(data)}}
	})
}

func (h *hubLinkAPI) setClientIps(c *gin.Context, link *model.HubLink) {
	var ips []model.InboundClientIps
	if isProtobufRequest(c) {
		var pbReq nodepb.InboundClientIpsList
		if err := readProtoBody(c, wirecodec.MaxDecodedConfigBytes, &pbReq, func(raw []byte) error {
			return nodepb.ValidateRepeatedCount(raw, 1, 1<<20)
		}); err != nil {
			hubFail(c, err)
			return
		}
		ips = runtime.InboundClientIPsFromProto(&pbReq)
	} else if err := c.ShouldBindJSON(&ips); err != nil {
		hubFail(c, err)
		return
	}
	if view, ok := h.view(c, link); ok {
		hubDone(c, h.inboundService.MergeInboundClientIps(ownClientIps(view, ips)))
	}
}

// descendants is empty: the hub's own nodes are not the connected panel's business.
func (h *hubLinkAPI) descendants(c *gin.Context, _ *model.HubLink) {
	writeNodeObj(c, []any{}, nil, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_Descendants{Descendants: runtime.NodeSummaryListToProto(nil)}}
	})
}

func (h *hubLinkAPI) refusals(c *gin.Context, link *model.HubLink) {
	rows, err := h.hubService.Conflicts(link.Id)
	jsonObj(c, rows, err)
}

func (h *hubLinkAPI) clearRefusals(c *gin.Context, link *model.HubLink) {
	var req bulkResetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	jsonMsg(c, "", h.hubService.ClearRefused(link.Id, req.Emails))
}

func (h *hubLinkAPI) leave(c *gin.Context, link *model.HubLink) {
	_, needRestart, err := h.hubService.Leave(context.WithoutCancel(c.Request.Context()), link.Id)
	h.changed(c, needRestart, err)
}

func (h *hubLinkAPI) join(c *gin.Context, link *model.HubLink) {
	hubDone(c, h.hubService.Join(link.Id))
}
