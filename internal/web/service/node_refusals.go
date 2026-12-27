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
	"github.com/mhsanaei/3x-ui/v3/internal/xray"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func init() {
	runtime.MirroredClients = func(nodeID, inboundID int) []string {
		mirrored, err := mirroredClients(database.GetDB(), nodeID, inboundID)
		if err != nil {
			logger.Warning("list the clients only seen on node", nodeID, ":", err)
		}
		return mirrored
	}
	runtime.OnClientRefusal = func(nodeID int, email, reason string) {
		refused := []model.NodePanelConflict{{Email: nameKey(email), Reason: reason}}
		if err := runSerializedTx(func(tx *gorm.DB) error {
			return recordClientRefusals(tx, nodeID, refused)
		}); err != nil {
			logger.Warning("record a refused client, node", nodeID, ":", err)
		}
	}
}

// clientDigest changes whenever the client's name or any of its secrets does.
func clientDigest(record *model.ClientRecord) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		nameKey(record.Email), record.UUID, record.Password, record.Auth, record.Secret,
		record.PrivateKey, record.PublicKey, record.PreSharedKey, record.AllowedIPs,
	}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// recordClientRefusals remembers refusals with the node inbounds each client was
// on, so it can be put back once it changes. It must run before they are detached.
func recordClientRefusals(tx *gorm.DB, nodeID int, refused []model.NodePanelConflict) error {
	now := time.Now().UnixMilli()
	for _, refusal := range refused {
		var record model.ClientRecord
		// A client known only from this node is not this panel's to report.
		err := ownClientsOfNode(tx.Model(&model.ClientRecord{}), nodeID).
			Where("LOWER(clients.email) = ?", refusal.Email).Take(&record).Error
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
		row := model.NodeClientRefusal{NodeId: nodeID, ClientId: record.Id}
		var stored []model.NodeClientRefusal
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
		row.Credential, row.InboundIds = clientDigest(&record), slices.Compact(attached)
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// forgetClientRefusals drops inbounds the user detached a refused client from.
func forgetClientRefusals(clientID int, inboundIDs []int) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		var rows []model.NodeClientRefusal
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

// hideRefusedClients strips this panel's refused names from a node's snapshot:
// what the node lists under them is somebody else's client.
func hideRefusedClients(tx *gorm.DB, nodeID int, snap *runtime.TrafficSnapshot) error {
	var names []string
	if err := tx.Table("node_client_refusals AS refusal").
		Joins("JOIN clients AS client ON client.id = refusal.client_id AND client.email = refusal.email").
		Where("refusal.node_id = ?", nodeID).Pluck("client.email", &names).Error; err != nil || len(names) == 0 {
		return err
	}
	refused := make(map[string]bool, len(names))
	for _, name := range names {
		refused[nameKey(name)] = true
	}
	for _, inbound := range snap.Inbounds {
		if inbound == nil {
			continue
		}
		inbound.ClientStats = slices.DeleteFunc(inbound.ClientStats, func(t xray.ClientTraffic) bool { return refused[nameKey(t.Email)] })
		fields, ok := settingsObject(inbound.Settings)
		if !ok {
			continue
		}
		entries, ok := fields["clients"].([]any)
		if !ok {
			continue
		}
		kept := slices.DeleteFunc(slices.Clone(entries), func(entry any) bool {
			_, email := clientEntryEmail(entry)
			return refused[nameKey(email)]
		})
		if len(kept) == len(entries) {
			continue
		}
		fields["clients"] = kept
		settings, err := encodeSettings(fields)
		if err != nil {
			return err
		}
		inbound.Settings = settings
	}
	return nil
}

// keepRefused takes this panel's refused clients out of the ones a snapshot
// detached: the node turning a client down does not mean the panel dropped it.
func keepRefused(tx *gorm.DB, nodeID int, detached map[int]struct{}) error {
	var ids []int
	if err := tx.Model(&model.NodeClientRefusal{}).Where("node_id = ?", nodeID).Pluck("client_id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		delete(detached, id)
	}
	return nil
}

// refusedEveryClient reports that refusals alone explain an empty roster.
func refusedEveryClient(tx *gorm.DB, inboundID int) bool {
	var unexplained int64
	err := tx.Table("client_inbounds AS link").
		Joins("JOIN inbounds AS inbound ON inbound.id = link.inbound_id").
		Where("link.inbound_id = ?", inboundID).
		Where("NOT EXISTS (SELECT 1 FROM node_client_refusals AS refusal WHERE refusal.node_id = inbound.node_id AND refusal.client_id = link.client_id)").
		Count(&unexplained).Error
	return err == nil && unexplained == 0
}

// rosterNames are the lower-case client names the snapshot's inbounds list.
func rosterNames(snap *runtime.TrafficSnapshot) map[string]bool {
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
			names[nameKey(client.Email)] = true
		}
	}
	return names
}

// SettleClientRefusals runs after a node's snapshot: it drops refusals that no
// longer apply and puts back clients that were renamed or re-keyed since.
func (s *NodeService) SettleClientRefusals(ctx context.Context, nodeID int, snap *runtime.TrafficSnapshot) (bool, error) {
	db := database.GetDB().WithContext(ctx)
	if snap.PanelEpoch != 0 {
		if err := db.Model(&model.Node{}).Where("id = ? AND COALESCE(panel_name, '') <> ?", nodeID, snap.PanelName).
			Update("panel_name", snap.PanelName).Error; err != nil {
			return false, err
		}
	}
	var rows []model.NodeClientRefusal
	if err := db.Where("node_id = ?", nodeID).Find(&rows).Error; err != nil {
		return false, err
	}
	listed := map[string]bool{}
	for _, refusal := range snap.Refused {
		listed[refusal.Email] = true
	}
	roster := rosterNames(snap)
	known := map[string]bool{}
	var changed []model.NodeClientRefusal
	var clear []string
	for _, row := range rows {
		var record model.ClientRecord
		err := db.First(&record, row.ClientId).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
		gone := err != nil
		key := nameKey(row.Email)
		switch {
		case gone, roster[key] && !listed[key] && clientDigest(&record) == row.Credential:
			clear = append(clear, key)
		case clientDigest(&record) != row.Credential:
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
	// The node may still list a name this panel renamed, deleted or detached.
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
		// The next sync clears them again if the node cannot be told now.
		if err := s.clearNodeRefusals(ctx, nodeID, clear); err != nil {
			logger.Warning("clear stale refusals, node", nodeID, ":", err)
		}
	}
	return s.reattachRefused(nodeID, changed)
}

func (s *NodeService) clearNodeRefusals(ctx context.Context, nodeID int, emails []string) error {
	n, err := s.GetById(nodeID)
	if err != nil {
		return err
	}
	return s.withNodeRemote(ctx, n, func(ctx context.Context, rt *runtime.Remote) error {
		return rt.ClearClientRefusals(ctx, emails)
	})
}

// reattachRefused puts clients back on their node inbounds and resends the rosters.
func (s *NodeService) reattachRefused(nodeID int, rows []model.NodeClientRefusal) (bool, error) {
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

// ClientRefusal is one of this panel's clients a node would not take.
type ClientRefusal struct {
	NodeId   int    `json:"nodeId" example:"1"`
	NodeName string `json:"nodeName" example:"node-1"`
	Email    string `json:"email" example:"alice"`
	Reason   string `json:"reason" example:"name_used_by_panel"`
	SeenAt   int64  `json:"seenAt" example:"1767225600000"`
	// Suggestion is a name nobody on this panel has.
	Suggestion string `json:"suggestion" example:"alice-office"`
}

// nameSlug keeps what a client name may hold.
func nameSlug(name string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.' {
			return r
		}
		return '-'
	}, name), "-.")
}

// ClientRefusals lists the refused clients of every node, each with a free new name.
func (s *NodeService) ClientRefusals() ([]ClientRefusal, error) {
	db := database.GetDB()
	var rows []struct {
		NodeId    int
		NodeName  string
		PanelName string
		Email     string
		Reason    string
		SeenAt    int64
	}
	if err := db.Table("node_client_refusals AS refusal").
		Select("refusal.node_id, node.name AS node_name, node.panel_name, client.email, refusal.reason, refusal.seen_at").
		Joins("JOIN nodes AS node ON node.id = refusal.node_id").
		// A client renamed since the refusal is waiting to be sent again, not refused.
		Joins("JOIN clients AS client ON client.id = refusal.client_id AND client.email = refusal.email").
		Order("refusal.node_id, client.email").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ClientRefusal, 0, len(rows))
	suggested := map[string]bool{}
	for _, row := range rows {
		// A name the node's admin chose for this panel says whose client it is.
		base, first := row.Email, 2
		if suffix := nameSlug(row.PanelName); suffix != "" {
			base, first = row.Email+"-"+suffix, 1
		}
		next := base
		if first == 2 {
			next = base + "-2"
		}
		for i := first + 1; ; i++ {
			var taken int64
			if err := db.Model(&model.ClientRecord{}).Where("LOWER(email) = ?", nameKey(next)).Count(&taken).Error; err != nil {
				return nil, err
			}
			if taken == 0 && !suggested[nameKey(next)] {
				break
			}
			next = base + "-" + strconv.Itoa(i)
		}
		suggested[nameKey(next)] = true
		out = append(out, ClientRefusal{NodeId: row.NodeId, NodeName: row.NodeName, Email: row.Email, Reason: row.Reason, SeenAt: row.SeenAt, Suggestion: next})
	}
	return out, nil
}

// ClientRename asks for new names for refused clients of one node.
type ClientRename struct {
	NodeId int                `json:"nodeId"`
	Items  []ClientRenameItem `json:"items"`
}

// ClientRenameItem renames one client.
type ClientRenameItem struct {
	Email    string `json:"email"`
	NewEmail string `json:"newEmail"`
}

// RenameRefused renames refused clients through the ordinary client update
// and sends them to the node right away. It returns the names it could not change.
func (s *NodeService) RenameRefused(req *ClientRename) (bool, []string, error) {
	db := database.GetDB()
	clients := &ClientService{}
	var needRestart bool
	var failed []string
	var renamed []model.NodeClientRefusal
	var clear []string
	for _, item := range req.Items {
		var row model.NodeClientRefusal
		if err := db.Table("node_client_refusals AS refusal").Select("refusal.*").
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
		clear = append(clear, nameKey(item.Email))
	}
	if len(renamed) == 0 {
		return needRestart, failed, nil
	}
	if err := s.clearNodeRefusals(context.Background(), req.NodeId, clear); err != nil {
		logger.Warning("clear renamed refusals, node", req.NodeId, ":", err)
	}
	restart, err := s.reattachRefused(req.NodeId, renamed)
	return needRestart || restart, failed, err
}

// RetryRefused makes the node decide every refused client again.
func (s *NodeService) RetryRefused(id int) (bool, error) {
	var rows []model.NodeClientRefusal
	if err := database.GetDB().Where("node_id = ?", id).Find(&rows).Error; err != nil || len(rows) == 0 {
		return false, err
	}
	if err := database.GetDB().Where("node_id = ?", id).Delete(&model.NodeClientRefusal{}).Error; err != nil {
		return false, err
	}
	return s.reattachRefused(id, rows)
}

const nodeCallTimeout = 30 * time.Second

// withNodeRemote runs one call against a node, through its outbound if it has one.
func (s *NodeService) withNodeRemote(ctx context.Context, n *model.Node, call func(context.Context, *runtime.Remote) error) error {
	ctx, cancel := context.WithTimeout(ctx, nodeCallTimeout)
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
