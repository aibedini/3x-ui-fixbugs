package job

import (
	"context"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// HubLinkReapJob finishes removing the clients of disconnected panels.
type HubLinkReapJob struct {
	hubService  service.HubService
	xrayService service.XrayService
}

func NewHubLinkReapJob() *HubLinkReapJob { return new(HubLinkReapJob) }

func (j *HubLinkReapJob) Run() {
	needRestart, err := j.hubService.ReapDetached(context.Background())
	if needRestart {
		j.xrayService.SetToNeedRestart()
	}
	if err != nil {
		logger.Warning("remove clients of disconnected panels failed:", err)
	}
}
