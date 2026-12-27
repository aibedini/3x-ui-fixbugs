package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrPanelDisconnected refuses a write from a panel this server has cut off.
var ErrPanelDisconnected = errors.New("this panel is disconnected from the node")

// errPanelBack stops a cleanup overtaken by a reconnect, whose push now decides.
var errPanelBack = errors.New("the panel is connected again")

// PanelPush identifies the connected panel whose write is being applied.
type PanelPush struct {
	Id       int
	Declared bool
}

// panelMerge is one panel's change to one inbound. It never removes or
// overwrites a client only other panels have.
type panelMerge struct {
	panelID  int
	declared bool
	// evict is this server's own cleanup of a cut panel: remove names, lower-case.
	evict  bool
	remove map[string]bool

	claim, accepted, dropped []string
	refused                  []model.NodePanelConflict
	// accountsToo lets a cut take the panel's proxy accounts, not only clients.
	accountsToo  bool
	accountsRead bool
	accounts     []string
}

func nameKey(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// panelClaims answers who claims each name, anywhere and on one inbound.
type panelClaims struct {
	mine, theirs, theirsHere map[string]bool
}

func loadPanelClaims(tx *gorm.DB, panelID, inboundID int) (panelClaims, error) {
	claims := panelClaims{map[string]bool{}, map[string]bool{}, map[string]bool{}}
	var rows []struct {
		Email     string
		PanelId   int
		InboundId int
	}
	err := tx.Table("node_panel_clients AS claim").
		Select("client.email AS email, claim.panel_id AS panel_id, claim.inbound_id AS inbound_id").
		Joins("JOIN clients AS client ON client.id = claim.client_id").
		Scan(&rows).Error
	for _, row := range rows {
		key := nameKey(row.Email)
		if row.PanelId == panelID {
			claims.mine[key] = true
			continue
		}
		claims.theirs[key] = true
		if row.InboundId == inboundID {
			claims.theirsHere[key] = true
		}
	}
	return claims, err
}

// foreign reports a name only other panels claim.
func (c panelClaims) foreign(key string) bool { return c.theirs[key] && !c.mine[key] }

func sameCredential(protocol model.Protocol, a, b model.Client) bool {
	credential := rosterCredential(protocol, a)
	return credential != "" && credential == rosterCredential(protocol, b)
}

// entryClients parses raw settings.clients entries.
func entryClients(entries []any) ([]model.Client, error) {
	settings, err := encodeSettings(map[string]any{"clients": entries})
	if err != nil {
		return nil, err
	}
	return ParseInboundSettingsClients(settings)
}

func entryClient(entry any) (model.Client, error) {
	clients, err := entryClients([]any{entry})
	if err != nil || len(clients) == 0 {
		return model.Client{}, err
	}
	return clients[0], nil
}

func (m *panelMerge) lock(tx *gorm.DB) error {
	var panel model.NodePanel
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&panel, m.panelID).Error; err != nil {
		return err
	}
	switch {
	case !m.evict && panel.State != model.NodePanelActive:
		return ErrPanelDisconnected
	case m.evict && panel.State == model.NodePanelActive:
		return errPanelBack
	}
	return nil
}

func (m *panelMerge) refuse(key, reason string) {
	m.refused = append(m.refused, model.NodePanelConflict{Email: key, Reason: reason})
}

// namesake is what this server already holds under a pushed name.
type namesake struct {
	record   model.ClientRecord
	found    bool
	attached bool
}

func lookupNamesake(tx *gorm.DB, key string) (namesake, error) {
	var out namesake
	err := tx.Where("LOWER(email) = ?", key).Take(&out.record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.found = true
	var links int64
	err = tx.Model(&model.ClientInbound{}).Where("client_id = ?", out.record.Id).Count(&links).Error
	out.attached = links > 0
	return out, err
}

// roster merges the panel's pushed client list into the inbound's stored one. It
// returns the clients to save and the names the record sync must not rewrite.
func (m *panelMerge) roster(tx *gorm.DB, inbound, stored *model.Inbound, fields map[string]any,
	storedClients, pushed []model.Client, guid string,
) ([]model.Client, map[string]struct{}, error) {
	if err := m.lock(tx); err != nil {
		return nil, nil, err
	}
	claims, err := loadPanelClaims(tx, m.panelID, stored.Id)
	if err != nil {
		return nil, nil, err
	}
	var conflicted []string
	if err := tx.Model(&model.NodePanelConflict{}).Where("panel_id = ?", m.panelID).Pluck("email", &conflicted).Error; err != nil {
		return nil, nil, err
	}
	var owned []string
	if guid = strings.TrimSpace(guid); guid != "" {
		if err := tx.Model(&model.ClientRecord{}).Where("replica_owner_guid = ?", guid).Pluck("email", &owned).Error; err != nil {
			return nil, nil, err
		}
	}
	provenance := make(map[string]bool, len(owned))
	for _, email := range owned {
		provenance[nameKey(email)] = true
	}

	storedFields, _ := settingsObject(stored.Settings)
	storedEntries, _ := storedFields["clients"].([]any)
	onInbound := map[string]any{}
	for _, entry := range storedEntries {
		if _, email := clientEntryEmail(entry); nameKey(email) != "" {
			onInbound[nameKey(email)] = entry
		}
	}
	pushedCredentials := map[string]bool{}
	for _, client := range pushed {
		if credential := rosterCredential(inbound.Protocol, client); credential != "" {
			pushedCredentials[credential] = true
		}
	}

	m.claim, m.accepted, m.dropped, m.refused = nil, nil, nil, nil
	if err := m.mergeAccounts(tx, stored, fields); err != nil {
		return nil, nil, err
	}
	var otherPanels int64
	if err := tx.Model(&model.NodePanel{}).Where("id <> ?", m.panelID).Count(&otherPanels).Error; err != nil {
		return nil, nil, err
	}
	mirrored := map[string]bool{}
	for _, email := range inbound.MirroredClients {
		mirrored[nameKey(email)] = true
	}
	retained := map[string]struct{}{}
	listed := map[string]bool{}
	out := make([]any, 0, len(storedEntries)+len(pushed))
	var kept []any
	keep := func(entry any) {
		_, email := clientEntryEmail(entry)
		kept = append(kept, entry)
		retained[strings.TrimSpace(email)] = struct{}{}
	}

	tunnel := inbound.Protocol == model.WireGuard || inbound.Protocol == model.AmneziaWG
	taken := map[string]bool{}
	if tunnel {
		for _, client := range storedClients {
			for _, address := range client.AllowedIPs {
				taken[address] = true
			}
		}
	}

	entries, _ := fields["clients"].([]any)
	for _, entry := range entries {
		_, email := clientEntryEmail(entry)
		key := nameKey(email)
		if key == "" || listed[key] {
			out = append(out, entry)
			continue
		}
		listed[key] = true
		client, err := entryClient(entry)
		if err != nil {
			return nil, nil, err
		}
		// A copy the panel only saw here is no statement that the client is its own.
		stale := mirrored[key] && !claims.mine[key]
		if current, here := onInbound[key]; here {
			before, err := entryClient(current)
			if err != nil {
				return nil, nil, err
			}
			differs := !sameCredential(inbound.Protocol, client, before)
			switch {
			case claims.theirs[key]:
				// Stored stays: the panel's copy is stale, or it is sharing the client.
				keep(current)
				switch {
				case claims.mine[key]:
					m.claim = append(m.claim, key)
					if differs && m.declared {
						m.refuse(key, model.NameUsedByPanel)
					}
				case stale || !m.declared:
				case differs:
					m.refuse(key, model.NameUsedByPanel)
				default:
					m.claim = append(m.claim, key)
				}
			case !claims.mine[key] && differs && slices.Contains(conflicted, key):
				keep(current)
			default:
				out = append(out, entry)
				m.accepted = append(m.accepted, key)
				if claims.mine[key] {
					m.claim = append(m.claim, key)
				}
			}
			continue
		}
		same, err := lookupNamesake(tx, key)
		if err != nil {
			return nil, nil, err
		}
		var record model.Client
		if same.found {
			record = *same.record.ToClient()
		}
		differs := same.found && !sameCredential(inbound.Protocol, client, record)
		switch {
		case claims.theirs[key] && stale:
			continue
		case claims.foreign(key):
			if differs {
				m.refuse(key, model.NameUsedByPanel)
				continue
			}
			if !m.declared {
				continue
			}
			// The same name and secret on two panels is one client they share.
			shared, err := sharedEntry(record, client.Flow)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, shared)
			m.accepted = append(m.accepted, key)
			m.claim = append(m.claim, key)
			retained[strings.TrimSpace(email)] = struct{}{}
			continue
		case claims.theirs[key] && differs:
			m.refuse(key, model.NameUsedByPanel)
			continue
		case !claims.mine[key] && same.attached && differs && !provenance[key] &&
			rosterCredential(inbound.Protocol, record) != "":
			m.refuse(key, model.NameUsedOnNode)
			continue
		}
		// Nor may a copy bring back what another panel's departure took from here.
		if stale && !same.found && otherPanels > 0 {
			continue
		}
		if tunnel && slices.ContainsFunc(client.AllowedIPs, func(a string) bool { return taken[a] }) {
			m.refuse(key, model.AddressInUse)
			continue
		}
		for _, address := range client.AllowedIPs {
			taken[address] = true
		}
		out = append(out, entry)
		m.accepted = append(m.accepted, key)
		if !stale {
			m.claim = append(m.claim, key)
		}
		if claims.theirs[key] {
			retained[strings.TrimSpace(email)] = struct{}{}
		}
	}

	scoped := inbound.RosterScoped && inbound.Protocol == stored.Protocol
	removed := map[string]bool{}
	for _, email := range inbound.RemovedClients {
		removed[nameKey(email)] = true
	}
	for i, entry := range storedEntries {
		_, email := clientEntryEmail(entry)
		key := nameKey(email)
		if key == "" || listed[key] {
			continue
		}
		listed[key] = true
		var credential string
		if i < len(storedClients) {
			credential = rosterCredential(inbound.Protocol, storedClients[i])
		}
		switch {
		case claims.foreign(key):
			keep(entry)
		case claims.mine[key]:
			// Another panel on this inbound keeps a shared client alive.
			if claims.theirsHere[key] {
				keep(entry)
			} else {
				m.dropped = append(m.dropped, key)
			}
		case !scoped || removed[key] || provenance[key] || credential != "" && pushedCredentials[credential]:
			m.dropped = append(m.dropped, key)
		default:
			keep(entry)
		}
	}

	if len(kept) > 0 {
		// The push's own clients were fitted to its method and flow setting before this.
		method, _ := fields["method"].(string)
		regenerateMismatchedShadowsocksKeys(method, kept)
		if inbound.DisableFlow {
			clearClientFlows(kept)
		}
	}
	fields["clients"] = append(out, kept...)
	settings, err := encodeSettings(fields)
	if err != nil {
		return nil, nil, err
	}
	inbound.Settings = settings
	merged, err := ParseInboundSettingsClients(settings)
	return merged, retained, err
}

// cut takes the removed names off the stored settings, keeping any another panel claims there.
func (m *panelMerge) cut(tx *gorm.DB, stored *model.Inbound) (string, map[string]struct{}, error) {
	if err := m.lock(tx); err != nil {
		return "", nil, err
	}
	claims, err := loadPanelClaims(tx, m.panelID, stored.Id)
	if err != nil {
		return "", nil, err
	}
	fields, ok := settingsObject(stored.Settings)
	if !ok {
		return "", nil, errors.New("inbound settings are not valid JSON")
	}
	entries, _ := fields["clients"].([]any)
	m.claim, m.accepted, m.dropped, m.refused = nil, nil, nil, nil
	out := make([]any, 0, len(entries))
	retained := map[string]struct{}{}
	for _, entry := range entries {
		_, email := clientEntryEmail(entry)
		key := nameKey(email)
		if m.remove[key] && !claims.theirsHere[key] {
			m.dropped = append(m.dropped, key)
			continue
		}
		out = append(out, entry)
		retained[strings.TrimSpace(email)] = struct{}{}
		if claims.mine[key] && !m.remove[key] {
			m.claim = append(m.claim, key)
		}
	}
	fields["clients"] = out
	if m.accountsToo || m.evict {
		if err := m.cutAccounts(tx, stored, fields); err != nil {
			return "", nil, err
		}
	}
	settings, err := encodeSettings(fields)
	return settings, retained, err
}

// record writes claims and refusals in the transaction that changed membership,
// and on a cut deletes the records nobody else holds.
func (m *panelMerge) record(tx *gorm.DB, inboundID int) ([]string, error) {
	if err := tx.Where("panel_id = ? AND inbound_id = ?", m.panelID, inboundID).Delete(&model.NodePanelClient{}).Error; err != nil {
		return nil, err
	}
	if err := claimNames(tx, m.panelID, inboundID, m.claim); err != nil {
		return nil, err
	}
	for _, batch := range chunkStrings(slices.Concat(m.claim, m.accepted, m.dropped), sqlInChunk) {
		if err := tx.Where("panel_id = ? AND email IN ?", m.panelID, batch).Delete(&model.NodePanelConflict{}).Error; err != nil {
			return nil, err
		}
	}
	if err := m.saveAccounts(tx, inboundID); err != nil {
		return nil, err
	}
	if err := saveConflicts(tx, m.panelID, m.refused); err != nil {
		return nil, err
	}
	if !m.evict {
		return nil, nil
	}
	return deleteOrphanedClients(tx, m.dropped)
}

// claimNames records the panel's claim on the named clients attached to the inbound.
func claimNames(tx *gorm.DB, panelID, inboundID int, names []string) error {
	for _, batch := range chunkStrings(names, sqlInChunk) {
		var ids []int
		if err := tx.Table("client_inbounds AS link").Joins("JOIN clients AS client ON client.id = link.client_id").
			Where("link.inbound_id = ? AND LOWER(client.email) IN ?", inboundID, batch).
			Pluck("client.id", &ids).Error; err != nil {
			return err
		}
		rows := make([]model.NodePanelClient, len(ids))
		for i, id := range ids {
			rows[i] = model.NodePanelClient{PanelId: panelID, InboundId: inboundID, ClientId: id}
		}
		if len(rows) > 0 {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func saveConflicts(tx *gorm.DB, panelID int, refused []model.NodePanelConflict) error {
	now := time.Now().UnixMilli()
	for _, row := range refused {
		row.PanelId, row.SeenAt = panelID, now
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// deleteOrphanedClients removes the records a panel's departure left with no
// inbound and no other panel, returning their names.
func deleteOrphanedClients(tx *gorm.DB, names []string) ([]string, error) {
	var deleted []string
	for _, batch := range chunkStrings(names, sqlInChunk) {
		var records []model.ClientRecord
		if err := tx.Where("LOWER(email) IN ?", batch).Where(noClientMembership).
			Where("NOT EXISTS (SELECT 1 FROM node_panel_clients WHERE node_panel_clients.client_id = clients.id)").
			Find(&records).Error; err != nil {
			return nil, err
		}
		if len(records) == 0 {
			continue
		}
		ids := make([]int, 0, len(records))
		var emails, subIDs []string
		for i := range records {
			ids = append(ids, records[i].Id)
			emails = append(emails, records[i].Email)
			if sub := strings.TrimSpace(records[i].SubID); sub != "" {
				subIDs = append(subIDs, sub)
			}
		}
		if _, err := promoteClientReplicaRetirementsTx(tx, ids); err != nil {
			return nil, err
		}
		if err := adjustGroupBaselinesForRemovedTraffic(tx, emails); err != nil {
			return nil, err
		}
		if err := tx.Where("id IN ?", ids).Delete(&model.ClientRecord{}).Error; err != nil {
			return nil, err
		}
		if err := tx.Where("client_id IN ?", ids).Delete(&model.ClientExternalLink{}).Error; err != nil {
			return nil, err
		}
		if err := deleteUnownedOrphanHWIDs(tx, subIDs); err != nil {
			return nil, err
		}
		if err := deleteFinalOrphanTraffic(tx, emails); err != nil {
			return nil, err
		}
		deleted = append(deleted, emails...)
	}
	return deleted, nil
}

// addPanelInbound creates a panel's new inbound without the clients it may not
// have here, then claims the ones it brought.
func (s *InboundService) addPanelInbound(ctx context.Context, inbound *model.Inbound) (*model.Inbound, bool, error) {
	merge := &panelMerge{panelID: s.Panel.Id, declared: s.Panel.Declared}
	if fields, ok := settingsObject(inbound.Settings); ok {
		pushed, err := ParseInboundSettingsClients(inbound.Settings)
		if err != nil {
			return inbound, false, err
		}
		empty := &model.Inbound{Protocol: inbound.Protocol, Settings: "{}"}
		if _, _, err := merge.roster(database.GetDB(), inbound, empty, fields, nil, pushed, s.MasterGuid); err != nil {
			return inbound, false, err
		}
	}
	plain := *s
	plain.Panel = nil
	added, needRestart, err := plain.AddInboundContext(ctx, inbound)
	if err != nil {
		return added, needRestart, err
	}
	return added, needRestart, runSerializedTx(func(tx *gorm.DB) error {
		_, err := merge.record(tx, added.Id)
		return err
	})
}
