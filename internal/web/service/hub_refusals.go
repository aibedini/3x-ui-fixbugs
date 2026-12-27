package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func init() {
	runtime.OnHubRefusal = func(nodeID int, email, reason string) {
		refused := []model.HubLinkConflict{{Email: hubKey(email), Reason: reason}}
		if err := runSerializedTx(func(tx *gorm.DB) error {
			return recordHubRefusals(tx, nodeID, refused)
		}); err != nil {
			logger.Warning("hub: record a refused client, node", nodeID, ":", err)
		}
	}
}

// hubClientDigest changes whenever the client's name or any of its secrets does.
func hubClientDigest(record *model.ClientRecord) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		hubKey(record.Email), record.UUID, record.Password, record.Auth, record.Secret,
		record.PrivateKey, record.PublicKey, record.PreSharedKey, record.AllowedIPs,
	}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// recordHubRefusals remembers refusals with the hub inbounds each client was on,
// so it can be put back once it changes. It must run before they are detached.
func recordHubRefusals(tx *gorm.DB, nodeID int, refused []model.HubLinkConflict) error {
	now := time.Now().UnixMilli()
	for _, refusal := range refused {
		var record model.ClientRecord
		err := tx.Where("LOWER(email) = ?", refusal.Email).Take(&record).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		var attached []int
		if err := tx.Table("client_inbounds AS link").Joins("JOIN inbounds AS inbound ON inbound.id = link.inbound_id").
			Where("link.client_id = ? AND inbound.node_id = ?", record.Id, nodeID).
			Pluck("link.inbound_id", &attached).Error; err != nil {
			return err
		}
		row := model.NodeHubRefusal{NodeId: nodeID, ClientId: record.Id}
		var stored []model.NodeHubRefusal
		if err := tx.Where(&row).Limit(1).Find(&stored).Error; err != nil {
			return err
		}
		if len(stored) == 0 && len(attached) == 0 {
			continue
		}
		if len(stored) > 0 {
			attached = append(attached, stored[0].InboundIds...)
		}
		slices.Sort(attached)
		row.Email, row.Reason, row.SeenAt = record.Email, refusal.Reason, now
		row.Credential, row.InboundIds = hubClientDigest(&record), slices.Compact(attached)
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// forgetHubRefusals drops inbounds the user detached a refused client from.
func forgetHubRefusals(clientID int, inboundIDs []int) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		var rows []model.NodeHubRefusal
		if err := tx.Where("client_id = ?", clientID).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			left := slices.DeleteFunc(slices.Clone(row.InboundIds), func(id int) bool { return slices.Contains(inboundIDs, id) })
			if len(left) == len(row.InboundIds) {
				continue
			}
			var err error
			if len(left) == 0 {
				err = tx.Delete(&row).Error
			} else {
				row.InboundIds = left
				err = tx.Save(&row).Error
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// hubRosterNames are the lower-case client names the snapshot's inbounds list.
func hubRosterNames(snap *runtime.TrafficSnapshot) map[string]bool {
	names := map[string]bool{}
	for _, inbound := range snap.Inbounds {
		if inbound == nil {
			continue
		}
		clients, err := ParseInboundSettingsClients(inbound.Settings)
		if err != nil {
			continue
		}
		for _, client := range clients {
			names[hubKey(client.Email)] = true
		}
	}
	return names
}

// SettleHubRefusals runs after a hub's snapshot: it drops refusals that no longer
// apply and puts back clients that were renamed or re-keyed since.
func (s *NodeService) SettleHubRefusals(ctx context.Context, nodeID int, snap *runtime.TrafficSnapshot) (bool, error) {
	db := database.GetDB().WithContext(ctx)
	if snap.HubLinkName != "" {
		if err := db.Model(&model.Node{}).Where("id = ? AND COALESCE(hub_link_name, '') <> ?", nodeID, snap.HubLinkName).
			Update("hub_link_name", snap.HubLinkName).Error; err != nil {
			return false, err
		}
	}
	var rows []model.NodeHubRefusal
	if err := db.Where("node_id = ?", nodeID).Find(&rows).Error; err != nil {
		return false, err
	}
	listed := map[string]bool{}
	for _, refusal := range snap.HubRefused {
		listed[refusal.Email] = true
	}
	roster := hubRosterNames(snap)
	known := map[string]bool{}
	var changed []model.NodeHubRefusal
	var clear []string
	for _, row := range rows {
		var record model.ClientRecord
		err := db.First(&record, row.ClientId).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
		gone := err != nil
		key := hubKey(row.Email)
		switch {
		case gone, roster[key] && !listed[key] && hubClientDigest(&record) == row.Credential:
			clear = append(clear, key)
		case hubClientDigest(&record) != row.Credential:
			clear = append(clear, key)
			changed = append(changed, row)
		default:
			known[key] = true
			continue
		}
		if err := db.Delete(&row).Error; err != nil {
			return false, err
		}
	}
	// The hub may still list a name this panel renamed, deleted or detached.
	for name := range listed {
		var attached int64
		if err := db.Table("client_inbounds AS link").
			Joins("JOIN clients AS client ON client.id = link.client_id").
			Joins("JOIN inbounds AS inbound ON inbound.id = link.inbound_id").
			Where("LOWER(client.email) = ? AND inbound.node_id = ?", name, nodeID).Count(&attached).Error; err != nil {
			return false, err
		}
		if attached == 0 && !known[name] && !slices.Contains(clear, name) {
			clear = append(clear, name)
		}
	}
	if len(clear) > 0 {
		// The next sync clears them again if the hub cannot be told now.
		if err := s.clearHubRefusals(ctx, nodeID, clear); err != nil {
			logger.Warning("hub: clear stale refusals, node", nodeID, ":", err)
		}
	}
	return s.reattachToHub(nodeID, changed)
}

func (s *NodeService) clearHubRefusals(ctx context.Context, nodeID int, emails []string) error {
	n, err := s.GetById(nodeID)
	if err != nil {
		return err
	}
	return s.withHubRemote(ctx, n, func(ctx context.Context, rt *runtime.Remote) error {
		return rt.HubClearRefused(ctx, emails)
	})
}

// reattachToHub puts clients back on their hub inbounds and resends the rosters.
func (s *NodeService) reattachToHub(nodeID int, rows []model.NodeHubRefusal) (bool, error) {
	if len(rows) == 0 {
		return false, nil
	}
	db := database.GetDB()
	var needRestart bool
	var errs []error
	for _, row := range rows {
		var record model.ClientRecord
		if err := db.First(&record, row.ClientId).Error; err != nil {
			continue
		}
		var inbounds []int
		if err := db.Model(&model.Inbound{}).Where("node_id = ? AND id IN ?", nodeID, row.InboundIds).
			Pluck("id", &inbounds).Error; err != nil {
			return needRestart, err
		}
		if len(inbounds) == 0 {
			continue
		}
		result, restart, err := (&ClientService{}).BulkAttach(&InboundService{}, []string{record.Email}, inbounds)
		needRestart = needRestart || restart
		if err != nil {
			errs = append(errs, err)
		} else if len(result.Errors) > 0 {
			errs = append(errs, errors.New(result.Errors[0]))
		}
	}
	// A client still attached was skipped above; only a full push carries its change.
	if err := db.Transaction(func(tx *gorm.DB) error { return markNodeForFullPushTx(tx, nodeID) }); err != nil {
		return needRestart, errors.Join(append(errs, err)...)
	}
	forgetPushedInbounds(db, nodeID)
	return needRestart, errors.Join(errs...)
}

// HubRefusal is one of this panel's clients a hub would not take.
type HubRefusal struct {
	NodeId   int    `json:"nodeId" example:"1"`
	NodeName string `json:"nodeName" example:"hub-1"`
	Email    string `json:"email" example:"alice"`
	Reason   string `json:"reason" example:"name_used_by_panel"`
	SeenAt   int64  `json:"seenAt" example:"1767225600000"`
	// Suggestion is a name nobody on this panel has.
	Suggestion string `json:"suggestion" example:"alice-office"`
}

// hubNameSlug keeps what a client name may hold.
func hubNameSlug(name string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.' {
			return r
		}
		return '-'
	}, name), "-.")
}

// HubRefusals lists the refused clients of every hub, each with a free new name.
func (s *NodeService) HubRefusals() ([]HubRefusal, error) {
	db := database.GetDB()
	var rows []struct {
		NodeId      int
		NodeName    string
		HubLinkName string
		Email       string
		Reason      string
		SeenAt      int64
	}
	if err := db.Table("node_hub_refusals AS refusal").
		Select("refusal.node_id, node.name AS node_name, node.hub_link_name, client.email, refusal.reason, refusal.seen_at").
		Joins("JOIN nodes AS node ON node.id = refusal.node_id").
		// A client renamed since the refusal is waiting to be sent again, not refused.
		Joins("JOIN clients AS client ON client.id = refusal.client_id AND client.email = refusal.email").
		Order("refusal.node_id, client.email").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]HubRefusal, 0, len(rows))
	suggested := map[string]bool{}
	for _, row := range rows {
		suffix := hubNameSlug(row.HubLinkName)
		if suffix == "" {
			suffix = hubNameSlug(row.NodeName)
		}
		base := row.Email + "-" + suffix
		if suffix == "" {
			base = row.Email
		}
		next := base
		for i := 2; ; i++ {
			var taken int64
			if err := db.Model(&model.ClientRecord{}).Where("LOWER(email) = ?", hubKey(next)).Count(&taken).Error; err != nil {
				return nil, err
			}
			if taken == 0 && !suggested[hubKey(next)] {
				break
			}
			next = base + "-" + strconv.Itoa(i)
		}
		suggested[hubKey(next)] = true
		out = append(out, HubRefusal{NodeId: row.NodeId, NodeName: row.NodeName, Email: row.Email, Reason: row.Reason, SeenAt: row.SeenAt, Suggestion: next})
	}
	return out, nil
}

// HubRename asks for new names for refused clients of one hub.
type HubRename struct {
	NodeId int             `json:"nodeId"`
	Items  []HubRenameItem `json:"items"`
}

// HubRenameItem renames one client.
type HubRenameItem struct {
	Email    string `json:"email"`
	NewEmail string `json:"newEmail"`
}

// RenameHubRefused renames refused clients through the ordinary client update
// and sends them to the hub right away. It returns the names it could not change.
func (s *NodeService) RenameHubRefused(req *HubRename) (bool, []string, error) {
	db := database.GetDB()
	clients := &ClientService{}
	var needRestart bool
	var failed []string
	var renamed []model.NodeHubRefusal
	var clear []string
	for _, item := range req.Items {
		var row model.NodeHubRefusal
		if err := db.Table("node_hub_refusals AS refusal").Select("refusal.*").
			Joins("JOIN clients AS client ON client.id = refusal.client_id").
			Where("refusal.node_id = ? AND client.email = ?", req.NodeId, item.Email).Take(&row).Error; err != nil {
			failed = append(failed, item.Email+": not a refused client")
			continue
		}
		body, err := json.Marshal(map[string]string{"email": strings.TrimSpace(item.NewEmail)})
		if err != nil {
			return needRestart, failed, err
		}
		// Gone first, so a new refusal of the new name is recorded afresh.
		if err := db.Delete(&row).Error; err != nil {
			return needRestart, failed, err
		}
		restart, err := clients.UpdateByEmailJSON(&InboundService{}, item.Email, body)
		needRestart = needRestart || restart
		if err != nil {
			failed = append(failed, item.Email+": "+err.Error())
			if err := db.Create(&row).Error; err != nil {
				return needRestart, failed, err
			}
			continue
		}
		renamed = append(renamed, row)
		clear = append(clear, hubKey(item.Email))
	}
	if len(renamed) == 0 {
		return needRestart, failed, nil
	}
	if err := s.clearHubRefusals(context.Background(), req.NodeId, clear); err != nil {
		logger.Warning("hub: clear renamed refusals, node", req.NodeId, ":", err)
	}
	restart, err := s.reattachToHub(req.NodeId, renamed)
	return needRestart || restart, failed, err
}

// RetryHubRefused makes the hub decide every refused client again.
func (s *NodeService) RetryHubRefused(id int) (bool, error) {
	var rows []model.NodeHubRefusal
	if err := database.GetDB().Where("node_id = ?", id).Find(&rows).Error; err != nil || len(rows) == 0 {
		return false, err
	}
	if err := database.GetDB().Where("node_id = ?", id).Delete(&model.NodeHubRefusal{}).Error; err != nil {
		return false, err
	}
	return s.reattachToHub(id, rows)
}
