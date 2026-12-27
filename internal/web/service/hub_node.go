package service

import (
	"context"
	"errors"
	"slices"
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
func hubRefusedEveryClient(tx *gorm.DB, inboundID int, refused []model.HubLinkConflict) bool {
	var emails []string
	if err := tx.Table("client_inbounds AS link").Joins("JOIN clients AS client ON client.id = link.client_id").
		Where("link.inbound_id = ?", inboundID).Pluck("client.email", &emails).Error; err != nil {
		return false
	}
	names := make(map[string]bool, len(refused))
	for _, row := range refused {
		names[row.Email] = true
	}
	return !slices.ContainsFunc(emails, func(email string) bool { return !names[hubKey(email)] })
}

// hubAttachProtocols are the inbound protocols that serve clients.
var hubAttachProtocols = []model.Protocol{
	model.VMESS, model.VLESS, model.Trojan, model.Shadowsocks, model.Hysteria, model.TUIC,
	model.WireGuard, model.AmneziaWG, model.MTProto, model.MASQUE,
}

var hubAttachRunning sync.Map

// QueueHubAttach runs AttachAllToHub in the background, one run per node.
func QueueHubAttach(nodeID int, refused []model.HubLinkConflict) {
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
		needRestart, err := AttachAllToHub(context.Background(), nodeID, refused)
		if needRestart {
			(&XrayService{}).SetToNeedRestart()
		}
		if err != nil {
			logger.Warning("hub: attach all clients, node", nodeID, ":", err)
		}
	}()
}

// AttachAllToHub attaches every client of this panel that is missing from the
// hub's inbounds, skipping those the hub refused and has not seen change since.
func AttachAllToHub(ctx context.Context, nodeID int, refused []model.HubLinkConflict) (bool, error) {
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
	refusedByName := make(map[string][]model.HubLinkConflict, len(refused))
	for _, row := range refused {
		refusedByName[row.Email] = append(refusedByName[row.Email], row)
	}
	var needRestart bool
	var errs []error
	for _, inbound := range inbounds {
		var missing []model.ClientRecord
		if err := db.Where("sync_orphaned_at = 0 AND email <> '' AND COALESCE(replica_owner_guid, '') IN ?", []string{"", guid}).
			Where("NOT EXISTS (SELECT 1 FROM client_inbounds WHERE client_inbounds.client_id = clients.id AND client_inbounds.inbound_id = ?)", inbound.Id).
			Order("id").Find(&missing).Error; err != nil {
			return needRestart, err
		}
		emails := make([]string, 0, len(missing))
		for i := range missing {
			client := *missing[i].ToClient()
			unchanged := slices.ContainsFunc(refusedByName[hubKey(client.Email)], func(row model.HubLinkConflict) bool {
				return row.Credential == HubCredentialDigest(model.Protocol(row.Protocol), client)
			})
			if !unchanged {
				emails = append(emails, missing[i].Email)
			}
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
