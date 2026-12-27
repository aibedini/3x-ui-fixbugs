package service

import (
	"context"
	"errors"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"

	"gorm.io/gorm"
)

// takeHubEpoch stores a changed epoch. With inbounds already adopted the hub has
// dropped this panel's clients since, so the roster must go up before anything
// comes down: the node is marked dirty in the same transaction.
func takeHubEpoch(db *gorm.DB, nodeID, stored, reported int) (bool, error) {
	if reported == 0 || reported == stored {
		return false, nil
	}
	var pushFirst bool
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Node{}).Where("id = ?", nodeID).Update("hub_epoch", reported).Error; err != nil {
			return err
		}
		var adopted int64
		if err := tx.Model(&model.Inbound{}).Where("node_id = ?", nodeID).Count(&adopted).Error; err != nil {
			return err
		}
		if adopted == 0 {
			return nil
		}
		pushFirst = true
		return markNodeForFullPushTx(tx, nodeID)
	})
	if err == nil && pushFirst {
		forgetPushedInbounds(db, nodeID)
	}
	return pushFirst, err
}

// markNodeForFullPushTx makes the next reconcile resend every inbound, even one
// whose payload has not changed since the last delivery.
func markNodeForFullPushTx(tx *gorm.DB, nodeID int) error {
	if err := clearNodeDeliveredFingerprintsTx(tx, nodeID); err != nil {
		return err
	}
	return (&NodeService{}).MarkNodeDirtyTx(tx, nodeID)
}

func forgetPushedInbounds(db *gorm.DB, nodeID int) {
	mgr := runtime.GetManager()
	if mgr == nil {
		return
	}
	rt, err := mgr.RuntimeFor(&nodeID)
	if err != nil {
		return
	}
	remote, ok := rt.(*runtime.Remote)
	if !ok {
		return
	}
	var tags []string
	if err := db.Model(&model.Inbound{}).Where("node_id = ?", nodeID).Pluck("tag", &tags).Error; err != nil {
		logger.Warning("hub: list inbounds to resend:", err)
	}
	for _, tag := range tags {
		remote.ForgetPushedInbound(tag)
	}
}

// hubRefusedEveryClient reports that the hub's refusals explain an empty roster;
// any other empty roster keeps the clients and is pushed again.
func hubRefusedEveryClient(tx *gorm.DB, inboundID int) bool {
	var unexplained int64
	err := tx.Table("client_inbounds AS link").
		Joins("JOIN inbounds AS inbound ON inbound.id = link.inbound_id").
		Where("link.inbound_id = ?", inboundID).
		Where("NOT EXISTS (SELECT 1 FROM node_hub_refusals AS refusal WHERE refusal.node_id = inbound.node_id AND refusal.client_id = link.client_id)").
		Count(&unexplained).Error
	return err == nil && unexplained == 0
}

// hubAttachProtocols are the inbound protocols that serve clients.
var hubAttachProtocols = []model.Protocol{
	model.VMESS, model.VLESS, model.Trojan, model.Shadowsocks, model.Hysteria, model.TUIC,
	model.WireGuard, model.AmneziaWG, model.MTProto, model.MASQUE,
}

var hubAttachRunning sync.Map

// QueueHubSync settles refusals, then attaches all clients, one run per node.
func QueueHubSync(nodeID int, snap *runtime.TrafficSnapshot) {
	if _, busy := hubAttachRunning.LoadOrStore(nodeID, true); busy {
		return
	}
	go func() {
		defer hubAttachRunning.Delete(nodeID)
		end, allowed := BeginDatabaseWork()
		if !allowed {
			return
		}
		defer end()
		ctx := context.Background()
		needRestart, err := (&NodeService{}).SettleHubRefusals(ctx, nodeID, snap)
		if err != nil {
			logger.Warning("hub: settle refused clients, node", nodeID, ":", err)
		}
		attachRestart, err := AttachAllToHub(ctx, nodeID)
		if needRestart || attachRestart {
			(&XrayService{}).SetToNeedRestart()
		}
		if err != nil {
			logger.Warning("hub: attach all clients, node", nodeID, ":", err)
		}
	}()
}

// AttachAllToHub attaches every client of this panel that is missing from the
// hub's inbounds, skipping those the hub refused.
func AttachAllToHub(ctx context.Context, nodeID int) (bool, error) {
	db := database.GetDB().WithContext(ctx)
	var node model.Node
	if err := db.First(&node, nodeID).Error; err != nil {
		return false, err
	}
	if !node.Hub || !node.AttachAllClients || !node.Enable {
		return false, nil
	}
	var inbounds []model.Inbound
	if err := db.Select("id", "protocol").Where("node_id = ? AND protocol IN ?", nodeID, hubAttachProtocols).
		Order("id").Find(&inbounds).Error; err != nil {
		return false, err
	}
	guid, err := (&SettingService{}).GetPanelGuid()
	if err != nil {
		return false, err
	}
	twins, err := plainNodesOf(db, &node)
	if err != nil {
		return false, err
	}
	twinIDs := make([]int, len(twins))
	for i := range twins {
		twinIDs[i] = twins[i].Id
	}
	var needRestart bool
	var errs []error
	for _, inbound := range inbounds {
		var missing []model.ClientRecord
		if err := db.Where("sync_orphaned_at = 0 AND email <> '' AND COALESCE(replica_owner_guid, '') IN ?", []string{"", guid}).
			Where("NOT EXISTS (SELECT 1 FROM client_inbounds WHERE client_inbounds.client_id = clients.id AND client_inbounds.inbound_id = ?)", inbound.Id).
			Where("NOT EXISTS (SELECT 1 FROM node_hub_refusals WHERE node_hub_refusals.node_id = ? AND node_hub_refusals.client_id = clients.id)", nodeID).
			// Known only through an ordinary node of the same server: it may be another panel's client.
			Where(`(NOT EXISTS (SELECT 1 FROM client_inbounds AS twin JOIN inbounds ON inbounds.id = twin.inbound_id
					WHERE twin.client_id = clients.id AND inbounds.node_id IN ?)
				OR EXISTS (SELECT 1 FROM client_inbounds AS own JOIN inbounds ON inbounds.id = own.inbound_id
					WHERE own.client_id = clients.id AND (inbounds.node_id IS NULL OR inbounds.node_id NOT IN ?)))`, twinIDs, twinIDs).
			Order("id").Find(&missing).Error; err != nil {
			return needRestart, err
		}
		emails := make([]string, len(missing))
		for i := range missing {
			emails[i] = missing[i].Email
		}
		if len(emails) == 0 {
			continue
		}
		result, restart, err := (&ClientService{}).BulkAttach(&InboundService{}, emails, []int{inbound.Id})
		needRestart = needRestart || restart
		if err != nil {
			errs = append(errs, err)
		} else if len(result.Errors) > 0 {
			logger.Debug("hub: attach all, inbound", inbound.Id, ":", result.Errors[0])
		}
	}
	return needRestart, errors.Join(errs...)
}
