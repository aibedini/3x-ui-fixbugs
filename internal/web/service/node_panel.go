package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"

	"gorm.io/gorm"
)

const (
	panelNameMaxRunes = 64
	// panelSeenEvery throttles the last-seen write of a chatty panel.
	panelSeenEvery = 30 * time.Second
)

// NodePanelService manages the panels that have this server as their node.
type NodePanelService struct {
	clientService ClientService
}

// NodePanelView is one connected panel as this server's admin sees it.
type NodePanelView struct {
	Id          int    `json:"id" example:"1"`
	Name        string `json:"name" example:"office-panel"`
	Address     string `json:"address" example:"192.0.2.10"`
	State       string `json:"state" example:"active"`
	LastSeenAt  int64  `json:"lastSeenAt" example:"1767225600000"`
	CreatedAt   int64  `json:"createdAt" example:"1767225600000"`
	ClientCount int    `json:"clientCount" example:"128"`
	// ExclusiveCount is how many clients switching the panel off would remove.
	ExclusiveCount int   `json:"exclusiveCount" example:"120"`
	OnlineCount    int   `json:"onlineCount" example:"12"`
	ConflictCount  int   `json:"conflictCount" example:"0"`
	Usage          int64 `json:"usage" example:"1073741824"`
}

// cleanPanelName drops control characters and bounds a name a panel sent.
func cleanPanelName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))
	if runes := []rune(name); len(runes) > panelNameMaxRunes {
		name = string(runes[:panelNameMaxRunes])
	}
	return name
}

func uniquePanelName(tx *gorm.DB, base string, id int) (string, error) {
	name := base
	for i := 2; ; i++ {
		var count int64
		if err := tx.Model(&model.NodePanel{}).Where("LOWER(name) = ? AND id <> ?", strings.ToLower(name), id).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return name, nil
		}
		name = base + "-" + strconv.Itoa(i)
	}
}

// Visit returns the panel with this GUID, registering it on its first request.
func (s *NodePanelService) Visit(guid, hostname, address string) (*model.NodePanel, error) {
	var found []model.NodePanel
	if err := database.GetDB().Where("guid = ?", guid).Limit(1).Find(&found).Error; err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	if len(found) == 1 {
		panel := &found[0]
		if now-panel.LastSeenAt < panelSeenEvery.Milliseconds() {
			return panel, nil
		}
		updates := map[string]any{"last_seen_at": now, "address": address}
		// A seeded row has no name of its own until the panel first calls.
		if name := cleanPanelName(hostname); name != "" && panel.LastSeenAt == 0 && !panel.Renamed {
			unique, err := uniquePanelName(database.GetDB(), name, panel.Id)
			if err != nil {
				return nil, err
			}
			updates["name"], panel.Name = unique, unique
		}
		panel.LastSeenAt, panel.Address = now, address
		return panel, database.GetDB().Model(&model.NodePanel{}).Where("id = ?", panel.Id).Updates(updates).Error
	}
	panel := &model.NodePanel{Guid: guid, Address: address, State: model.NodePanelActive, Epoch: 1, LastSeenAt: now}
	err := runSerializedTx(func(tx *gorm.DB) error {
		base := cleanPanelName(hostname)
		if base == "" {
			base = address
		}
		name, err := uniquePanelName(tx, base, 0)
		if err != nil {
			return err
		}
		panel.Name = name
		return tx.Where(model.NodePanel{Guid: guid}).FirstOrCreate(panel).Error
	})
	return panel, err
}

func (s *NodePanelService) get(tx *gorm.DB, id int) (*model.NodePanel, error) {
	var panel model.NodePanel
	if err := tx.First(&panel, id).Error; err != nil {
		return nil, err
	}
	return &panel, nil
}

// Rename sets the admin's name for a panel, which the panel is then told.
func (s *NodePanelService) Rename(id int, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > panelNameMaxRunes || cleanPanelName(name) != name {
		return common.NewError("enter a name of up to 64 characters")
	}
	return runSerializedTx(func(tx *gorm.DB) error {
		panel, err := s.get(tx, id)
		if err != nil {
			return err
		}
		unique, err := uniquePanelName(tx, name, id)
		if err != nil {
			return err
		}
		if unique != name {
			return common.NewError("a connected panel with that name already exists")
		}
		return tx.Model(panel).Updates(map[string]any{"name": name, "renamed": true}).Error
	})
}

// Disconnect cuts a panel off and removes the clients only it has here.
func (s *NodePanelService) Disconnect(ctx context.Context, id int) (int, bool, error) {
	// The state commits first, so a push still in flight is refused by its own transaction.
	err := runSerializedTx(func(tx *gorm.DB) error {
		panel, err := s.get(tx, id)
		if err != nil {
			return err
		}
		return tx.Model(panel).Update("state", model.NodePanelDisconnected).Error
	})
	if err != nil {
		return 0, false, err
	}
	return s.evict(ctx, id)
}

// Connect lets a disconnected panel back in under a new epoch.
func (s *NodePanelService) Connect(id int) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		// Switching a panel off and on also gives back the inbounds it deleted.
		if err := tx.Where("panel_id = ?", id).Delete(&model.NodePanelHiddenInbound{}).Error; err != nil {
			return err
		}
		return tx.Model(&model.NodePanel{}).Where("id = ? AND state = ?", id, model.NodePanelDisconnected).
			Updates(map[string]any{"state": model.NodePanelActive, "epoch": gorm.Expr("epoch + 1")}).Error
	})
}

// Delete forgets a disconnected panel; its next request registers it again.
func (s *NodePanelService) Delete(ctx context.Context, id int) (bool, error) {
	panel, err := s.get(database.GetDB(), id)
	if err != nil {
		return false, err
	}
	if panel.State != model.NodePanelDisconnected {
		return false, common.NewError("disconnect the panel before removing it")
	}
	_, needRestart, err := s.evict(ctx, id)
	if err != nil {
		return needRestart, err
	}
	return needRestart, runSerializedTx(func(tx *gorm.DB) error {
		for _, row := range []any{&model.NodePanelClient{}, &model.NodePanelAccount{}, &model.NodePanelHiddenInbound{}, &model.NodePanelConflict{}} {
			if err := tx.Where("panel_id = ?", id).Delete(row).Error; err != nil {
				return err
			}
		}
		return tx.Delete(panel).Error
	})
}

// removeFrom takes names off one inbound through the ordinary update, so the
// running core and nodes learn of it like any other edit.
func (s *NodePanelService) removeFrom(ctx context.Context, panelID, inboundID int, remove map[string]bool, evict bool) (bool, error) {
	return s.cutInbound(ctx, inboundID, &panelMerge{panelID: panelID, evict: evict, remove: remove})
}

// cutInbound runs one panel's removal as an ordinary update of the inbound.
func (s *NodePanelService) cutInbound(ctx context.Context, inboundID int, cut *panelMerge) (bool, error) {
	inbounds := &InboundService{FromNodeSync: true, cut: cut}
	stored, err := inbounds.GetInbound(inboundID)
	if err != nil {
		return false, err
	}
	next := *stored
	_, needRestart, err := inbounds.UpdateInboundContext(ctx, &next)
	nodePushReceipt.Delete(inboundID)
	return needRestart, err
}

// evict removes every client only this panel has, from every inbound here.
func (s *NodePanelService) evict(ctx context.Context, panelID int) (int, bool, error) {
	db := database.GetDB()
	var claims []struct {
		Email     string
		ClientId  int
		InboundId int
		Shared    bool
	}
	if err := db.Raw(`SELECT client.email AS email, claim.client_id AS client_id, claim.inbound_id AS inbound_id,
			EXISTS (SELECT 1 FROM node_panel_clients AS other
				WHERE other.client_id = claim.client_id AND other.panel_id <> claim.panel_id) AS shared
		FROM node_panel_clients AS claim JOIN clients AS client ON client.id = claim.client_id
		WHERE claim.panel_id = ?`, panelID).Scan(&claims).Error; err != nil {
		return 0, false, err
	}
	targets := map[int]map[string]bool{}
	mark := func(inboundID int, email string) {
		if targets[inboundID] == nil {
			targets[inboundID] = map[string]bool{}
		}
		targets[inboundID][nameKey(email)] = true
	}
	exclusive := map[int]string{}
	for _, claim := range claims {
		mark(claim.InboundId, claim.Email)
		if !claim.Shared {
			exclusive[claim.ClientId] = claim.Email
		}
	}
	// A client only this panel has also leaves inbounds it was added to by hand.
	// Inbounds mirrored from this server's own nodes are not the panel's business.
	for _, batch := range chunkInts(slices.Collect(maps.Keys(exclusive)), sqlInChunk) {
		var memberships []model.ClientInbound
		if err := db.Where("client_id IN ? AND inbound_id IN (SELECT id FROM inbounds WHERE node_id IS NULL)", batch).
			Find(&memberships).Error; err != nil {
			return 0, false, err
		}
		for _, membership := range memberships {
			mark(membership.InboundId, exclusive[membership.ClientId])
		}
	}
	var proxies []int
	if err := db.Model(&model.NodePanelAccount{}).Where("panel_id = ?", panelID).
		Distinct("inbound_id").Pluck("inbound_id", &proxies).Error; err != nil {
		return 0, false, err
	}
	for _, inboundID := range proxies {
		if targets[inboundID] == nil {
			targets[inboundID] = map[string]bool{}
		}
	}
	var needRestart bool
	for _, inboundID := range slices.Sorted(maps.Keys(targets)) {
		restart, err := s.removeFrom(ctx, panelID, inboundID, targets[inboundID], true)
		needRestart = needRestart || restart
		if errors.Is(err, errPanelBack) {
			return len(exclusive), needRestart, nil
		}
		if err != nil {
			return 0, needRestart, err
		}
	}
	err := runSerializedTx(func(tx *gorm.DB) error {
		panel, err := s.get(tx, panelID)
		if err != nil || panel.State == model.NodePanelActive {
			return err
		}
		for _, row := range []any{&model.NodePanelClient{}, &model.NodePanelAccount{}, &model.NodePanelConflict{}} {
			if err := tx.Where("panel_id = ?", panelID).Delete(row).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return len(exclusive), needRestart, err
}

// ReapDisconnected finishes cleanups that a restart or an error left half done.
func (s *NodePanelService) ReapDisconnected(ctx context.Context) (bool, error) {
	var ids []int
	if err := database.GetDB().Model(&model.NodePanel{}).
		Where("state <> ? AND id IN (SELECT panel_id FROM node_panel_clients UNION SELECT panel_id FROM node_panel_accounts)", model.NodePanelActive).
		Pluck("id", &ids).Error; err != nil {
		return false, err
	}
	var needRestart bool
	var errs []error
	for _, id := range ids {
		_, restart, err := s.evict(ctx, id)
		needRestart = needRestart || restart
		errs = append(errs, err)
	}
	return needRestart, errors.Join(errs...)
}

// Conflicts lists the clients this server refused from a panel.
func (s *NodePanelService) Conflicts(id int) ([]model.NodePanelConflict, error) {
	rows := []model.NodePanelConflict{}
	err := database.GetDB().Where("panel_id = ?", id).Order("email").Find(&rows).Error
	return rows, err
}

// ClearRefused forgets refused names so the panel's next push decides them again.
func (s *NodePanelService) ClearRefused(panelID int, emails []string) error {
	for _, batch := range chunkStrings(emails, sqlInChunk) {
		keys := make([]string, len(batch))
		for i, email := range batch {
			keys[i] = nameKey(email)
		}
		if err := database.GetDB().Where("panel_id = ? AND email IN ?", panelID, keys).Delete(&model.NodePanelConflict{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// Panels lists the connected panels with what each one has here.
func (s *NodePanelService) Panels() ([]NodePanelView, error) {
	db := database.GetDB()
	var panels []model.NodePanel
	if err := db.Order("id").Find(&panels).Error; err != nil {
		return nil, err
	}
	var claims []struct {
		PanelId int
		Email   string
		Usage   int64
	}
	if err := db.Raw(`SELECT claim.panel_id AS panel_id, client.email AS email,
			COALESCE(MAX(stats.up + stats.down), 0) AS usage
		FROM node_panel_clients AS claim
		JOIN clients AS client ON client.id = claim.client_id
		LEFT JOIN client_traffics AS stats ON stats.email = client.email
		GROUP BY claim.panel_id, client.email`).Scan(&claims).Error; err != nil {
		return nil, err
	}
	var conflicts []struct {
		PanelId int
		Total   int
	}
	if err := db.Model(&model.NodePanelConflict{}).Select("panel_id, COUNT(*) AS total").Group("panel_id").Scan(&conflicts).Error; err != nil {
		return nil, err
	}
	online := map[string]bool{}
	for _, email := range (&InboundService{}).GetOnlineClients() {
		online[email] = true
	}
	out := make([]NodePanelView, len(panels))
	index := make(map[int]*NodePanelView, len(panels))
	for i, panel := range panels {
		out[i] = NodePanelView{
			Id: panel.Id, Name: panel.Name, Address: panel.Address, State: panel.State,
			LastSeenAt: panel.LastSeenAt, CreatedAt: panel.CreatedAt,
		}
		index[panel.Id] = &out[i]
	}
	holders := map[string]int{}
	for _, claim := range claims {
		holders[claim.Email]++
	}
	for _, claim := range claims {
		view := index[claim.PanelId]
		if view == nil {
			continue
		}
		view.ClientCount++
		if holders[claim.Email] == 1 {
			view.ExclusiveCount++
		}
		view.Usage += claim.Usage
		if online[claim.Email] {
			view.OnlineCount++
		}
	}
	for _, conflict := range conflicts {
		if view := index[conflict.PanelId]; view != nil {
			view.ConflictCount = conflict.Total
		}
	}
	return out, nil
}

// NodePanelClientView is one of a panel's clients on this server.
type NodePanelClientView struct {
	Email      string   `json:"email" example:"alice"`
	Enable     bool     `json:"enable" example:"true"`
	Inbounds   []string `json:"inbounds"`
	Usage      int64    `json:"usage" example:"1048576"`
	LastOnline int64    `json:"lastOnline" example:"1767225600000"`
	Online     bool     `json:"online" example:"false"`
}

// NodePanelClientPage is one page of a panel's clients.
type NodePanelClientPage struct {
	Items []NodePanelClientView `json:"items"`
	Total int64                 `json:"total" example:"128"`
}

// Clients pages through a panel's clients, filtered by a part of the name.
func (s *NodePanelService) Clients(panelID, page, size int, search string) (*NodePanelClientPage, error) {
	db := database.GetDB()
	size = min(max(size, 1), 100)
	page = max(page, 1)
	query := func() *gorm.DB {
		q := db.Model(&model.ClientRecord{}).
			Where("id IN (SELECT client_id FROM node_panel_clients WHERE panel_id = ?)", panelID)
		if search = strings.TrimSpace(search); search != "" {
			q = q.Where("LOWER(email) LIKE ?", "%"+strings.ToLower(search)+"%")
		}
		return q
	}
	out := &NodePanelClientPage{Items: []NodePanelClientView{}}
	if err := query().Count(&out.Total).Error; err != nil {
		return nil, err
	}
	var records []model.ClientRecord
	if err := query().Order("email").Offset((page - 1) * size).Limit(size).Find(&records).Error; err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return out, nil
	}
	ids := make([]int, len(records))
	emails := make([]string, len(records))
	for i := range records {
		ids[i], emails[i] = records[i].Id, records[i].Email
	}
	var links []struct {
		ClientId int
		Remark   string
		Tag      string
	}
	if err := db.Table("node_panel_clients AS claim").
		Select("claim.client_id AS client_id, inbound.remark AS remark, inbound.tag AS tag").
		Joins("JOIN inbounds AS inbound ON inbound.id = claim.inbound_id").
		Where("claim.panel_id = ? AND claim.client_id IN ?", panelID, ids).
		Order("inbound.id").Scan(&links).Error; err != nil {
		return nil, err
	}
	inbounds := map[int][]string{}
	for _, link := range links {
		name := link.Remark
		if name == "" {
			name = link.Tag
		}
		inbounds[link.ClientId] = append(inbounds[link.ClientId], name)
	}
	var stats []struct {
		Email      string
		Up         int64
		Down       int64
		LastOnline int64
	}
	if err := db.Table("client_traffics").Select("email, up, down, last_online").
		Where("email IN ?", emails).Scan(&stats).Error; err != nil {
		return nil, err
	}
	usage, lastOnline := map[string]int64{}, map[string]int64{}
	for _, stat := range stats {
		usage[stat.Email] = stat.Up + stat.Down
		lastOnline[stat.Email] = stat.LastOnline
	}
	online := map[string]bool{}
	for _, email := range (&InboundService{}).GetOnlineClients() {
		online[email] = true
	}
	for i := range records {
		record := &records[i]
		out.Items = append(out.Items, NodePanelClientView{
			Email: record.Email, Enable: record.Enable, Inbounds: inbounds[record.Id],
			Usage: usage[record.Email], LastOnline: lastOnline[record.Email], Online: online[record.Email],
		})
	}
	return out, nil
}

// Assign gives the clients on this server's own inbounds to one panel, or to
// none when panelID is 0. No client is removed.
func (s *NodePanelService) Assign(emails []string, panelID int) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		if panelID != 0 {
			panel, err := s.get(tx, panelID)
			if err != nil {
				return err
			}
			// The cleanup of a disconnected panel would remove what it was just given.
			if panel.State != model.NodePanelActive {
				return common.NewError("switch the panel on before giving it clients")
			}
		}
		for _, batch := range chunkStrings(emails, sqlInChunk) {
			keys := make([]string, len(batch))
			for i, email := range batch {
				keys[i] = nameKey(email)
			}
			var members []struct {
				ClientId  int
				InboundId int
			}
			if err := tx.Table("client_inbounds AS link").Select("link.client_id AS client_id, link.inbound_id AS inbound_id").
				Joins("JOIN clients AS client ON client.id = link.client_id").
				Joins("JOIN inbounds AS inbound ON inbound.id = link.inbound_id").
				Where("LOWER(client.email) IN ? AND inbound.node_id IS NULL", keys).Scan(&members).Error; err != nil {
				return err
			}
			for _, member := range members {
				if err := tx.Where("client_id = ? AND inbound_id = ?", member.ClientId, member.InboundId).
					Delete(&model.NodePanelClient{}).Error; err != nil {
					return err
				}
				nodePushReceipt.Delete(member.InboundId)
				if panelID == 0 {
					continue
				}
				if err := tx.Create(&model.NodePanelClient{PanelId: panelID, InboundId: member.InboundId, ClientId: member.ClientId}).Error; err != nil {
					return err
				}
			}
			if panelID != 0 {
				if err := tx.Where("panel_id = ? AND email IN ?", panelID, keys).Delete(&model.NodePanelConflict{}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}
