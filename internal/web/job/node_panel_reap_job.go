package job

import (
	"context"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// NodePanelReapJob finishes removing the clients of disconnected panels.
type NodePanelReapJob struct {
	nodePanels service.NodePanelService
	xray       service.XrayService
}

// NewNodePanelReapJob builds the job.
func NewNodePanelReapJob() *NodePanelReapJob { return &NodePanelReapJob{} }

// Run removes what a restart or an earlier error left behind.
func (j *NodePanelReapJob) Run() {
	needRestart, err := j.nodePanels.ReapDisconnected(context.Background())
	if needRestart {
		j.xray.SetToNeedRestart()
	}
	if err != nil {
		logger.Warning("clean up disconnected panels:", err)
	}
}
