package controller

import (
	"context"
	"errors"
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"

	"github.com/gin-gonic/gin"
)

var errNotAPanel = errors.New("not a connected panel")

// initPanelRoutes registers both sides: this server's connected panels, and the
// refusals this panel got from its own nodes.
func (a *NodeController) initPanelRoutes(g *gin.RouterGroup) {
	g.GET("/panels", a.panels)
	g.POST("/panels/rename/:id", a.panelRename)
	g.POST("/panels/setEnable/:id", a.panelSetEnable)
	g.POST("/panels/del/:id", a.panelDelete)
	g.GET("/panels/clients/:id", a.panelClients)
	g.GET("/panels/conflicts/:id", a.panelConflicts)
	g.POST("/panels/assign", a.panelAssign)

	g.POST("/panel/declare", a.panelDeclare)
	g.GET("/panel/refusals", a.panelOwnRefusals)
	g.POST("/panel/refusals/clear", a.panelClearRefusals)

	g.GET("/refusals", a.refusals)
	g.POST("/refusals/rename", a.refusalRename)
	g.POST("/refusals/retry/:id", a.refusalRetry)
}

// errorTitle leads an error only; the pages word their own success messages.
func errorTitle(c *gin.Context, err error) string {
	if err == nil {
		return ""
	}
	return I18nWeb(c, "somethingWentWrong")
}

func panelID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), errNotAPanel)
		return 0, false
	}
	return id, true
}

// panelsChanged tells open pages and the core about a change in who has what here.
func panelsChanged(needRestart bool) {
	if needRestart {
		(&service.XrayService{}).SetToNeedRestart()
	}
	websocket.BroadcastInvalidate(websocket.MessageTypeInbounds)
	notifyClientsChanged()
}

func (a *NodeController) panels(c *gin.Context) {
	rows, err := a.nodePanels.Panels()
	jsonMsgObj(c, errorTitle(c, err), rows, err)
}

type panelRequest struct {
	Name   string `json:"name" form:"name"`
	Enable bool   `json:"enable" form:"enable"`
}

func (a *NodeController) panelRename(c *gin.Context) {
	id, ok := panelID(c)
	if !ok {
		return
	}
	var req panelRequest
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	err := a.nodePanels.Rename(id, req.Name)
	jsonMsg(c, errorTitle(c, err), err)
}

func (a *NodeController) panelSetEnable(c *gin.Context) {
	id, ok := panelID(c)
	if !ok {
		return
	}
	var req panelRequest
	if err := c.ShouldBind(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	var removed int
	var needRestart bool
	var err error
	if req.Enable {
		err = a.nodePanels.Connect(id)
	} else {
		removed, needRestart, err = a.nodePanels.Disconnect(context.WithoutCancel(c.Request.Context()), id)
	}
	panelsChanged(needRestart)
	jsonMsgObj(c, errorTitle(c, err), gin.H{"removed": removed}, err)
}

func (a *NodeController) panelDelete(c *gin.Context) {
	id, ok := panelID(c)
	if !ok {
		return
	}
	needRestart, err := a.nodePanels.Delete(context.WithoutCancel(c.Request.Context()), id)
	panelsChanged(needRestart)
	jsonMsg(c, errorTitle(c, err), err)
}

func (a *NodeController) panelClients(c *gin.Context) {
	id, ok := panelID(c)
	if !ok {
		return
	}
	page, _ := strconv.Atoi(c.Query("page"))
	size, _ := strconv.Atoi(c.Query("pageSize"))
	rows, err := a.nodePanels.Clients(id, page, size, c.Query("search"))
	jsonMsgObj(c, errorTitle(c, err), rows, err)
}

func (a *NodeController) panelConflicts(c *gin.Context) {
	id, ok := panelID(c)
	if !ok {
		return
	}
	rows, err := a.nodePanels.Conflicts(id)
	jsonMsgObj(c, errorTitle(c, err), rows, err)
}

type panelAssignRequest struct {
	Emails  []string `json:"emails"`
	PanelId int      `json:"panelId"`
}

func (a *NodeController) panelAssign(c *gin.Context) {
	var req panelAssignRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	err := a.nodePanels.Assign(req.Emails, req.PanelId)
	panelsChanged(false)
	jsonMsg(c, errorTitle(c, err), err)
}

// callingPanel is the connected panel making this request.
func callingPanel(c *gin.Context) (*service.PanelPush, bool) {
	panel := panelOf(c)
	if panel == nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), errNotAPanel)
		return nil, false
	}
	return panel, true
}

func (a *NodeController) panelDeclare(c *gin.Context) {
	panel, ok := callingPanel(c)
	if !ok {
		return
	}
	var req runtime.PanelDeclare
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	err := a.nodePanels.Declare(panel.Id, &req)
	panelsChanged(false)
	jsonMsg(c, errorTitle(c, err), err)
}

func (a *NodeController) panelOwnRefusals(c *gin.Context) {
	panel, ok := callingPanel(c)
	if !ok {
		return
	}
	rows, err := a.nodePanels.Conflicts(panel.Id)
	jsonObj(c, rows, err)
}

func (a *NodeController) panelClearRefusals(c *gin.Context) {
	panel, ok := callingPanel(c)
	if !ok {
		return
	}
	var req bulkResetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	err := a.nodePanels.ClearRefused(panel.Id, req.Emails)
	jsonMsg(c, errorTitle(c, err), err)
}

func (a *NodeController) refusals(c *gin.Context) {
	rows, err := a.nodeService.ClientRefusals()
	jsonObj(c, rows, err)
}

func (a *NodeController) refusalRename(c *gin.Context) {
	req := &service.ClientRename{}
	if err := c.ShouldBindJSON(req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return
	}
	needRestart, failed, err := a.nodeService.RenameRefused(req)
	a.reattached(c, needRestart, failed, err)
}

func (a *NodeController) refusalRetry(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "get"), err)
		return
	}
	needRestart, err := a.nodeService.RetryRefused(id)
	a.reattached(c, needRestart, nil, err)
}

func (a *NodeController) reattached(c *gin.Context, needRestart bool, failed []string, err error) {
	panelsChanged(needRestart)
	jsonMsgObj(c, errorTitle(c, err), failed, err)
}
