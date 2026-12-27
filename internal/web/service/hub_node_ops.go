package service

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"

	"gorm.io/gorm"
)

const hubCallTimeout = 30 * time.Second

// ErrHubUnreachable reports a hub that could not be told of a leave or join.
var ErrHubUnreachable = errors.New("could not reach the hub")

// HubNodeRequest connects this panel to a hub with a connection code.
type HubNodeRequest struct {
	Code                string   `json:"code" form:"code"`
	Name                string   `json:"name" form:"name"`
	AllowPrivateAddress bool     `json:"allowPrivateAddress" form:"allowPrivateAddress"`
	AttachAllClients    bool     `json:"attachAllClients" form:"attachAllClients"`
	InboundTags         []string `json:"inboundTags" form:"inboundTags"`
}

// HubPreview is what a connection code leads to, before anything is saved.
type HubPreview struct {
	URL      string                        `json:"url" example:"https://hub.example.com:2053/"`
	Host     string                        `json:"host" example:"hub.example.com"`
	Inbounds []runtime.RemoteInboundOption `json:"inbounds"`
}

// applyHubCode points a node at the hub a connection code names.
func applyHubCode(n *model.Node, code string) (HubCode, error) {
	decoded, err := DecodeHubCode(code)
	if err != nil {
		return decoded, err
	}
	u, err := url.Parse(decoded.URL)
	if err != nil {
		return decoded, err
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		return decoded, err
	}
	n.Scheme, n.Address, n.Port, n.BasePath, n.ApiToken = u.Scheme, u.Hostname(), number, u.Path, decoded.Token
	n.Hub = true
	if n.TlsVerifyMode == "mtls" {
		n.TlsVerifyMode = "verify"
	}
	return decoded, nil
}

// testHubCode reads a code, proves the hub answers it and lists its inbounds.
func (s *NodeService) testHubCode(ctx context.Context, req *HubNodeRequest) (*model.Node, *HubPreview, error) {
	n := &model.Node{Name: strings.TrimSpace(req.Name), Enable: true, AllowPrivateAddress: req.AllowPrivateAddress, TlsVerifyMode: "verify"}
	decoded, err := applyHubCode(n, req.Code)
	if err != nil {
		return nil, nil, err
	}
	if n.Name == "" {
		n.Name = net.JoinHostPort(n.Address, strconv.Itoa(n.Port))
	}
	if err := s.normalize(n); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, hubCallTimeout)
	defer cancel()
	inbounds, err := runtime.NewRemote(n, nil).ListInboundOptions(ctx)
	if err != nil {
		if runtime.IsHubDisconnected(err) {
			return nil, nil, common.NewError("the hub has disconnected this panel")
		}
		return nil, nil, common.NewError(FriendlyProbeError(err.Error()))
	}
	return n, &HubPreview{URL: decoded.URL, Host: n.Name, Inbounds: inbounds}, nil
}

// PreviewHub tests a connection code without saving anything.
func (s *NodeService) PreviewHub(ctx context.Context, req *HubNodeRequest) (*HubPreview, error) {
	_, preview, err := s.testHubCode(ctx, req)
	return preview, err
}

// ConnectHub adds the hub named by a connection code as a node.
func (s *NodeService) ConnectHub(ctx context.Context, req *HubNodeRequest) (*NodeView, error) {
	n, preview, err := s.testHubCode(ctx, req)
	if err != nil {
		return nil, err
	}
	n.AttachAllClients = req.AttachAllClients
	n.InboundSyncMode = "all"
	if len(req.InboundTags) > 0 && len(req.InboundTags) < len(preview.Inbounds) {
		n.InboundSyncMode, n.InboundTags = "selected", req.InboundTags
	}
	if err := s.Create(n); err != nil {
		return nil, err
	}
	return toNodeView(n), nil
}

// withHubRemote runs one call against the hub, through the node's outbound if it has one.
func (s *NodeService) withHubRemote(ctx context.Context, n *model.Node, call func(context.Context, *runtime.Remote) error) error {
	ctx, cancel := context.WithTimeout(ctx, hubCallTimeout)
	defer cancel()
	if n.OutboundTag == "" {
		return call(ctx, runtime.NewRemote(n, nil))
	}
	var err error
	if refused := s.withOutboundBridge(n.Id, n.OutboundTag, func(proxyURL string) {
		err = call(ctx, runtime.NewRemote(n, staticEgressResolver(proxyURL)))
	}); refused != nil {
		return refused
	}
	return err
}

// setHubEnable leaves or rejoins the hub before the local switch moves, so the
// switch never claims a state the hub does not have.
func (s *NodeService) setHubEnable(n *model.Node, enable bool) error {
	err := s.withHubRemote(context.Background(), n, func(ctx context.Context, rt *runtime.Remote) error {
		if enable {
			return rt.HubJoin(ctx)
		}
		return rt.HubLeave(ctx)
	})
	switch {
	case runtime.IsHubDisconnected(err):
		return common.NewError("the hub has disconnected this panel; ask for it to be connected again there")
	case err != nil:
		logger.Warning("hub switch for node", n.Id, "failed:", err)
		return common.NewError("could not reach the hub, nothing was changed; try again or disconnect this panel on the hub")
	}
	InvalidateSubData()
	if !enable {
		return nil
	}
	return runSerializedTx(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Node{}).Where("id = ?", n.Id).Update("hub_cut", false).Error; err != nil {
			return err
		}
		return markNodeForFullPushTx(tx, n.Id)
	})
}

// DeleteHubNode leaves the hub and removes its inbounds here; this panel's
// clients stay. With force an unreachable hub is left to be cleaned up there.
func (s *NodeService) DeleteHubNode(id int, force bool) error {
	n, err := s.GetById(id)
	if err != nil {
		return err
	}
	err = s.withHubRemote(context.Background(), n, func(ctx context.Context, rt *runtime.Remote) error {
		return rt.HubLeave(ctx)
	})
	if err != nil && !force {
		logger.Warning("leave hub before delete, node", id, ":", err)
		return ErrHubUnreachable
	}
	// Disabled first, so removing the inbounds pushes nothing to the hub.
	if err := s.setNodeEnableLocal(id, false); err != nil {
		return err
	}
	var tags []string
	if err := runSerializedTx(func(tx *gorm.DB) error {
		var inbounds []model.Inbound
		if err := tx.Select("id", "tag").Where("node_id = ?", id).Find(&inbounds).Error; err != nil {
			return err
		}
		for _, inbound := range inbounds {
			if err := (&InboundService{}).deleteInboundRow(tx, inbound.Id); err != nil {
				return err
			}
			tags = append(tags, inbound.Tag)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, tag := range tags {
		InvalidateSubData()
		if _, err := (&XraySettingService{}).RemoveInboundTagReferences(tag); err != nil {
			logger.Warning("remove routing references of hub inbound:", err)
		}
	}
	return s.Delete(id)
}

// HubRefused lists this panel's clients the hub would not take.
func (s *NodeService) HubRefused(ctx context.Context, id int) ([]model.HubLinkConflict, error) {
	n, err := s.GetById(id)
	if err != nil || !n.Hub {
		return []model.HubLinkConflict{}, err
	}
	rows := []model.HubLinkConflict{}
	err = s.withHubRemote(ctx, n, func(ctx context.Context, rt *runtime.Remote) error {
		found, err := rt.HubRefused(ctx)
		rows = append(rows, found...)
		return err
	})
	return rows, err
}

// RetryHubRefused makes the hub decide the refused clients again.
func (s *NodeService) RetryHubRefused(ctx context.Context, id int) error {
	n, err := s.GetById(id)
	if err != nil || !n.Hub {
		return err
	}
	err = s.withHubRemote(ctx, n, func(ctx context.Context, rt *runtime.Remote) error {
		rows, err := rt.HubRefused(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		emails := make([]string, len(rows))
		for i := range rows {
			emails[i] = rows[i].Email
		}
		return rt.HubClearRefused(ctx, emails)
	})
	if err != nil {
		return err
	}
	if err := database.GetDB().Transaction(func(tx *gorm.DB) error { return markNodeForFullPushTx(tx, id) }); err != nil {
		return err
	}
	forgetPushedInbounds(database.GetDB(), id)
	return nil
}
