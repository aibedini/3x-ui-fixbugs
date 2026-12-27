package controller

import (
	"context"
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"

	"github.com/gin-gonic/gin"
)

// HubController manages the panels connected to this one.
type HubController struct {
	hubService  service.HubService
	xrayService service.XrayService
}

// NewHubController registers the connected-panel routes.
func NewHubController(g *gin.RouterGroup) *HubController {
	a := &HubController{}
	g.GET("/links", a.links)
	g.POST("/links/add", a.add)
	g.POST("/links/newCode/:id", a.newCode)
	g.POST("/links/rename/:id", a.rename)
	g.POST("/links/disconnect/:id", a.disconnect)
	g.POST("/links/connect/:id", a.connect)
	g.POST("/links/del/:id", a.del)
	g.GET("/links/:id/conflicts", a.conflicts)
	// A connected panel's own calls are answered by hubLinkGate before these.
	g.POST("/leave", a.notALink)
	g.POST("/join", a.notALink)
	g.GET("/refusals", a.notALink)
	g.POST("/refusals/clear", a.notALink)
	return a
}

type hubLinkRequest struct {
	Name string `json:"name" form:"name"`
	URL  string `json:"url" form:"url"`
}

// hubErrorTitle leads an error only; the pages word their own success messages.
func hubErrorTitle(c *gin.Context, err error) string {
	if err == nil {
		return ""
	}
	return I18nWeb(c, "somethingWentWrong")
}

func hubLinkID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), errInvalidHubLink)
		return 0, false
	}
	return id, true
}

// changed tells open pages and the core about a change in who may use this server.
func (a *HubController) changed(needRestart bool) {
	if needRestart {
		a.xrayService.SetToNeedRestart()
	}
	websocket.BroadcastInvalidate(websocket.MessageTypeInbounds)
	notifyClientsChanged()
}

func (a *HubController) links(c *gin.Context) {
	links, err := a.hubService.Links()
	jsonObj(c, links, err)
}

func (a *HubController) add(c *gin.Context) {
	var req hubLinkRequest
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	code, err := a.hubService.AddLink(req.Name, req.URL)
	jsonMsgObj(c, hubErrorTitle(c, err), code, err)
}

func (a *HubController) newCode(c *gin.Context) {
	id, ok := hubLinkID(c)
	if !ok {
		return
	}
	var req hubLinkRequest
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	code, err := a.hubService.NewCode(id, req.URL)
	jsonMsgObj(c, hubErrorTitle(c, err), code, err)
}

func (a *HubController) rename(c *gin.Context) {
	id, ok := hubLinkID(c)
	if !ok {
		return
	}
	var req hubLinkRequest
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	err := a.hubService.RenameLink(id, req.Name)
	jsonMsg(c, hubErrorTitle(c, err), err)
}

func (a *HubController) disconnect(c *gin.Context) {
	id, ok := hubLinkID(c)
	if !ok {
		return
	}
	// The cleanup must finish even if the browser goes away.
	removed, needRestart, err := a.hubService.Disconnect(context.WithoutCancel(c.Request.Context()), id)
	a.changed(needRestart)
	jsonMsgObj(c, hubErrorTitle(c, err), gin.H{"removed": removed}, err)
}

func (a *HubController) connect(c *gin.Context) {
	id, ok := hubLinkID(c)
	if !ok {
		return
	}
	err := a.hubService.Connect(id)
	jsonMsg(c, hubErrorTitle(c, err), err)
}

func (a *HubController) del(c *gin.Context) {
	id, ok := hubLinkID(c)
	if !ok {
		return
	}
	needRestart, err := a.hubService.DeleteLink(context.WithoutCancel(c.Request.Context()), id)
	a.changed(needRestart)
	jsonMsg(c, hubErrorTitle(c, err), err)
}

func (a *HubController) conflicts(c *gin.Context) {
	id, ok := hubLinkID(c)
	if !ok {
		return
	}
	rows, err := a.hubService.Conflicts(id)
	jsonObj(c, rows, err)
}

func (a *HubController) notALink(c *gin.Context) {
	jsonMsg(c, I18nWeb(c, "somethingWentWrong"), errInvalidHubLink)
}
