package controller

import (
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

func bindHubNode(c *gin.Context) (*service.HubNodeRequest, bool) {
	req := &service.HubNodeRequest{}
	if err := c.ShouldBind(req); err != nil {
		jsonMsg(c, I18nWeb(c, "somethingWentWrong"), err)
		return nil, false
	}
	return req, true
}

func (a *NodeController) hubPreview(c *gin.Context) {
	req, ok := bindHubNode(c)
	if !ok {
		return
	}
	preview, err := a.nodeService.PreviewHub(c.Request.Context(), req)
	jsonMsgObj(c, I18nWeb(c, "somethingWentWrong"), preview, err)
}

func (a *NodeController) hubConnect(c *gin.Context) {
	req, ok := bindHubNode(c)
	if !ok {
		return
	}
	view, err := a.nodeService.ConnectHub(c.Request.Context(), req)
	jsonMsgObj(c, I18nWeb(c, "pages.nodes.toasts.add"), view, err)
}

func (a *NodeController) hubRefused(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "get"), err)
		return
	}
	rows, err := a.nodeService.HubRefused(c.Request.Context(), id)
	jsonObj(c, rows, err)
}

func (a *NodeController) hubRetry(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "get"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.nodes.toasts.update"), a.nodeService.RetryHubRefused(c.Request.Context(), id))
}
