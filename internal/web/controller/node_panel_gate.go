package controller

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec/nodepb"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

const (
	panelKey     = "node_panel"
	panelViewKey = "node_panel_view"
)

// pushingGuid is the GUID of an authenticated panel's push, or "" for anyone else.
func pushingGuid(c *gin.Context) string {
	if !c.GetBool("api_authed") || c.GetHeader(wirecodec.MasterPushHeader) == "" {
		return ""
	}
	guid := strings.TrimSpace(c.GetHeader(wirecodec.MasterGuidHeader))
	if len(guid) > 64 || strings.ContainsFunc(guid, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return ""
	}
	return guid
}

// panelGate registers the calling panel, refuses a disconnected one and notes
// what it must not see. Requests from anyone else pass untouched.
func (a *APIController) panelGate(c *gin.Context) {
	guid := pushingGuid(c)
	if guid == "" {
		c.Next()
		return
	}
	hostname, _ := url.PathUnescape(c.GetHeader(wirecodec.PanelHostHeader))
	panel, err := a.nodePanels.Visit(guid, hostname, getRemoteIp(c))
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	caps := c.Writer.Header().Get(wirecodec.CapsHeader)
	c.Header(wirecodec.PanelEpochHeader, strconv.Itoa(panel.Epoch))
	if panel.Renamed {
		c.Header(wirecodec.PanelNameHeader, url.PathEscape(panel.Name))
	}
	if panel.State != model.NodePanelActive {
		writeRefusal(c, http.StatusForbidden, wirecodec.PanelDisconnectedCode, service.ErrPanelDisconnected.Error())
		c.Abort()
		return
	}
	refused, err := a.nodePanels.Conflicts(panel.Id)
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if len(refused) > 0 {
		c.Header(wirecodec.PanelRefusedHeader, "1")
	}
	push := &service.PanelPush{Id: panel.Id, Declared: panel.DeclaredEpoch == panel.Epoch}
	c.Set(panelKey, push)
	if push.Declared {
		view, err := a.nodePanels.View(panel.Id)
		if err != nil {
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		if view != nil {
			c.Set(panelViewKey, view)
			c.Header(wirecodec.PanelFilteredHeader, "1")
			// The compact snapshot is not filtered, so this panel takes the plain lists.
			caps = withoutCaps(caps, wirecodec.CapTrafficSnapshot, wirecodec.CapTrafficSnapshotStructureParts)
		}
	}
	c.Header(wirecodec.CapsHeader, strings.TrimPrefix(caps+","+wirecodec.CapPanelClients, ","))
	c.Next()
}

func withoutCaps(header string, drop ...string) string {
	var kept []string
	for _, cap := range strings.Split(header, ",") {
		if cap != "" && !strings.Contains(","+strings.Join(drop, ",")+",", ","+cap+",") {
			kept = append(kept, cap)
		}
	}
	return strings.Join(kept, ",")
}

func writeRefusal(c *gin.Context, status int, code, msg string) {
	if wantsProtobufResponse(c) {
		writeProtoEnvelope(c, status, &nodepb.Envelope{Success: false, Code: code, Msg: msg})
		return
	}
	c.JSON(status, gin.H{"success": false, "code": code, "msg": msg})
}

// panelOf is the connected panel making this request, or nil.
func panelOf(c *gin.Context) *service.PanelPush {
	if value, ok := c.Get(panelKey); ok {
		return value.(*service.PanelPush)
	}
	return nil
}

// viewOf filters this request's answers; nil hides nothing.
func viewOf(c *gin.Context) *service.PanelView {
	if value, ok := c.Get(panelViewKey); ok {
		return value.(*service.PanelView)
	}
	return nil
}

// writeApplied finishes a client write the panel rules handled on their own.
func writeApplied(c *gin.Context, needRestart bool, write service.ClientWrite, response *service.ClientNodeApplyResponse, err error) {
	panelsChanged(needRestart)
	if err == nil && write.Refused != "" {
		writeRefusal(c, http.StatusOK, wirecodec.ClientNameTakenCode, write.Refused)
		return
	}
	title := ""
	if err != nil {
		title = I18nWeb(c, "somethingWentWrong")
	}
	writeNodeMsgObj(c, title, response, err, func() *nodepb.Envelope {
		return clientNodeApplyEnvelope(response)
	})
}

// admitAdd applies the ownership rules to a panel's new client. done means the
// request is answered; otherwise claim runs after the ordinary write succeeded.
func (a *ClientController) admitAdd(c *gin.Context, client model.Client, inboundIDs []int) (claim func(), done bool) {
	panel := panelOf(c)
	if panel == nil {
		return func() {}, false
	}
	write, needRestart, err := a.nodePanels.AdmitAdd(panel.Id, client, inboundIDs)
	if err != nil || write.Done {
		writeApplied(c, needRestart, write, nil, err)
		return nil, true
	}
	return func() {
		if err := a.nodePanels.Claim(panel.Id, client.Email, write.Claim); err != nil {
			logger.Warning("claim a connected panel's client:", err)
		}
	}, false
}

// admitUpdate reports that the panel rules answered an edit.
func (a *ClientController) admitUpdate(c *gin.Context, email string, client model.Client) bool {
	panel := panelOf(c)
	if panel == nil {
		return false
	}
	write, err := a.nodePanels.AdmitUpdate(panel.Id, email, client)
	if err != nil || write.Done {
		writeApplied(c, false, write, nil, err)
		return true
	}
	return false
}

// release reports that a panel's delete or detach left others holding the client.
func (a *ClientController) release(c *gin.Context, email string, inboundIDs []int) bool {
	panel := panelOf(c)
	if panel == nil {
		return false
	}
	handled, needRestart, err := a.nodePanels.Release(context.WithoutCancel(c.Request.Context()), panel.Id, email, inboundIDs)
	if !handled && err == nil {
		return false
	}
	writeApplied(c, needRestart, service.ClientWrite{}, &service.ClientNodeApplyResponse{DeleteOutcome: "applied"}, err)
	return true
}

// retired answers the retirement of a replica other panels still use.
func (a *ClientController) retired(c *gin.Context, req runtime.RetireReplicaRequest) bool {
	panel := panelOf(c)
	if panel == nil {
		return false
	}
	handled, needRestart, err := a.nodePanels.Release(c.Request.Context(), panel.Id, req.Email, nil)
	if !handled && err == nil {
		return false
	}
	panelsChanged(needRestart)
	title := ""
	if err != nil {
		title = I18nWeb(c, "somethingWentWrong")
	}
	writeNodeMsgObj(c, title, gin.H{"retireOutcome": "applied"}, err, func() *nodepb.Envelope {
		return &nodepb.Envelope{Obj: &nodepb.Envelope_RetireReplica{
			RetireReplica: &nodepb.RetireReplicaResult{RetireOutcome: "applied"},
		}}
	})
	return true
}

// writable narrows a panel's reset or report to clients it may touch.
func writable(c *gin.Context, emails []string) []string {
	if view := viewOf(c); view != nil {
		return view.Emails(emails)
	}
	return emails
}
