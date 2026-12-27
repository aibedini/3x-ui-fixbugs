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

// This file is the panel's side of a node that tracks which panel has which client.

// ownClientsOfNode matches clients this panel has beyond what the node itself
// showed it: placed somewhere else, or created, imported or claimed here.
func ownClientsOfNode(query *gorm.DB, nodeID int) *gorm.DB {
	return query.Where(`(EXISTS (SELECT 1 FROM client_inbounds AS elsewhere JOIN inbounds ON inbounds.id = elsewhere.inbound_id
			WHERE elsewhere.client_id = clients.id AND (inbounds.node_id IS NULL OR inbounds.node_id <> ?))
		OR clients.replica_provenance IN ?)`, nodeID, []string{
		model.ClientReplicaProvenanceLocal, model.ClientReplicaProvenanceImport, model.ClientReplicaProvenanceLocalClaimed,
	})
}

// declaration lists this panel's clients on one node's inbounds.
func declaration(ctx context.Context, nodeID, epoch int) (runtime.PanelDeclare, error) {
	out := runtime.PanelDeclare{Epoch: epoch, Clients: []runtime.DeclaredClient{}}
	db := database.GetDB().WithContext(ctx)
	var inbounds []model.Inbound
	if err := db.Select("id", "tag", "protocol").Where("node_id = ?", nodeID).Order("id").Find(&inbounds).Error; err != nil {
		return out, err
	}
	index := map[int]int{}
	for _, inbound := range inbounds {
		var records []model.ClientRecord
		query := db.Model(&model.ClientRecord{}).
			Joins("JOIN client_inbounds AS link ON link.client_id = clients.id AND link.inbound_id = ?", inbound.Id)
		if err := ownClientsOfNode(query, nodeID).Order("clients.id").Find(&records).Error; err != nil {
			return out, err
		}
		for i := range records {
			at, ok := index[records[i].Id]
			if !ok {
				at = len(out.Clients)
				index[records[i].Id] = at
				out.Clients = append(out.Clients, runtime.DeclaredClient{Email: records[i].Email})
			}
			out.Clients[at].Inbounds = append(out.Clients[at].Inbounds, runtime.DeclaredInbound{
				Tag:        runtime.NodeInboundTag(nodeID, inbound.Tag),
				Credential: runtime.CredentialDigest(rosterCredential(inbound.Protocol, *records[i].ToClient())),
			})
		}
	}
	return out, nil
}

// DeclareToNode tells a node which clients are this panel's when the node asks
// for it with a new epoch. Nothing may be adopted from the node before this.
func (s *NodeService) DeclareToNode(ctx context.Context, n *model.Node, rt *runtime.Remote, epoch int) error {
	declare, err := declaration(ctx, n.Id, epoch)
	if err != nil {
		return err
	}
	if err := rt.DeclareClients(ctx, declare); err != nil {
		return err
	}
	return storeDeclaredEpoch(database.GetDB(), n.Id, epoch)
}

// storeDeclaredEpoch records the declaration. With inbounds already adopted the
// node may hide or have dropped clients, so the roster goes up before anything comes down.
func storeDeclaredEpoch(db *gorm.DB, nodeID, epoch int) error {
	var pushFirst bool
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Node{}).Where("id = ?", nodeID).Update("panel_epoch", epoch).Error; err != nil {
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
	return err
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
		logger.Warning("list inbounds to resend:", err)
	}
	for _, tag := range tags {
		remote.ForgetPushedInbound(tag)
	}
}

// attachAllProtocols are the inbound protocols that serve clients.
var attachAllProtocols = []model.Protocol{
	model.VMESS, model.VLESS, model.Trojan, model.Shadowsocks, model.Hysteria, model.TUIC,
	model.WireGuard, model.AmneziaWG, model.MTProto, model.MASQUE,
}

var nodeClientSyncRunning sync.Map

// QueueNodeClientSync settles refusals, then attaches all clients, one run per node.
func QueueNodeClientSync(nodeID int, snap *runtime.TrafficSnapshot) {
	if _, busy := nodeClientSyncRunning.LoadOrStore(nodeID, true); busy {
		return
	}
	go func() {
		defer nodeClientSyncRunning.Delete(nodeID)
		end, allowed := BeginDatabaseWork()
		if !allowed {
			return
		}
		defer end()
		ctx := context.Background()
		needRestart, err := (&NodeService{}).SettleClientRefusals(ctx, nodeID, snap)
		if err != nil {
			logger.Warning("settle refused clients, node", nodeID, ":", err)
		}
		attachRestart, err := AttachAllToNode(ctx, nodeID)
		if needRestart || attachRestart {
			(&XrayService{}).SetToNeedRestart()
		}
		if err != nil {
			logger.Warning("attach all clients, node", nodeID, ":", err)
		}
	}()
}

// AttachAllToNode attaches every client of this panel that is missing from a
// node's inbounds, skipping those the node refused or only ever showed itself.
func AttachAllToNode(ctx context.Context, nodeID int) (bool, error) {
	db := database.GetDB().WithContext(ctx)
	var node model.Node
	if err := db.First(&node, nodeID).Error; err != nil {
		return false, err
	}
	if !node.AttachAllClients || !node.Enable || node.PanelCut {
		return false, nil
	}
	var inbounds []model.Inbound
	if err := db.Select("id", "protocol").Where("node_id = ? AND protocol IN ?", nodeID, attachAllProtocols).
		Order("id").Find(&inbounds).Error; err != nil {
		return false, err
	}
	guid, err := (&SettingService{}).GetPanelGuid()
	if err != nil {
		return false, err
	}
	var needRestart bool
	var errs []error
	for _, inbound := range inbounds {
		var emails []string
		if err := db.Model(&model.ClientRecord{}).
			Where("sync_orphaned_at = 0 AND email <> '' AND COALESCE(replica_owner_guid, '') IN ?", []string{"", guid}).
			Where("NOT EXISTS (SELECT 1 FROM client_inbounds WHERE client_inbounds.client_id = clients.id AND client_inbounds.inbound_id = ?)", inbound.Id).
			Where("NOT EXISTS (SELECT 1 FROM node_client_refusals WHERE node_client_refusals.node_id = ? AND node_client_refusals.client_id = clients.id)", nodeID).
			// Known only from this node: it may well be the node's own or another panel's.
			Where(`(NOT EXISTS (SELECT 1 FROM client_inbounds AS link WHERE link.client_id = clients.id)
				OR EXISTS (SELECT 1 FROM client_inbounds AS elsewhere JOIN inbounds ON inbounds.id = elsewhere.inbound_id
					WHERE elsewhere.client_id = clients.id AND (inbounds.node_id IS NULL OR inbounds.node_id <> ?)))`, nodeID).
			Order("id").Pluck("email", &emails).Error; err != nil {
			return needRestart, err
		}
		if len(emails) == 0 {
			continue
		}
		result, restart, err := (&ClientService{}).BulkAttach(&InboundService{}, slices.Clone(emails), []int{inbound.Id})
		needRestart = needRestart || restart
		if err != nil {
			errs = append(errs, err)
		} else if len(result.Errors) > 0 {
			logger.Debug("attach all, inbound", inbound.Id, ":", result.Errors[0])
		}
	}
	return needRestart, errors.Join(errs...)
}

// mirroredClients are those on a node inbound that this panel only saw there.
func mirroredClients(tx *gorm.DB, nodeID, inboundID int) ([]string, error) {
	listed := func() *gorm.DB {
		return tx.Model(&model.ClientRecord{}).
			Joins("JOIN client_inbounds AS link ON link.client_id = clients.id AND link.inbound_id = ?", inboundID)
	}
	var all, own []string
	if err := listed().Order("clients.id").Pluck("clients.email", &all).Error; err != nil || len(all) == 0 {
		return nil, err
	}
	if err := ownClientsOfNode(listed(), nodeID).Pluck("clients.email", &own).Error; err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(email string) bool { return slices.Contains(own, email) }), nil
}
