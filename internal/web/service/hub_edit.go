package service

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrHubLinkInactive refuses a write from a link that is no longer connected.
var ErrHubLinkInactive = errors.New("this panel is disconnected from the hub")

// errHubLinkBack stops a cleanup overtaken by a reconnect, whose push now decides.
var errHubLinkBack = errors.New("the panel is connected again")

// hubEdit is one link's change to one inbound; every other client stays as stored.
type hubEdit struct {
	linkID int
	// evict marks the hub's own cleanup, which may run on an inactive link.
	evict bool
	// roster means push lists every client the link has on the inbound.
	roster bool
	push   []any
	remove map[string]bool // lower-case names

	claim, dropped []string
	refused        []model.HubLinkConflict
}

func hubKey(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// hubNameOwners answers who claims each name, anywhere and on one inbound.
type hubNameOwners struct {
	mine, mineHere, theirs, theirsHere map[string]bool
}

func loadHubNameOwners(tx *gorm.DB, linkID, inboundID int) (hubNameOwners, error) {
	owners := hubNameOwners{map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}}
	var rows []struct {
		Email     string
		LinkId    int
		InboundId int
	}
	err := tx.Table("hub_link_clients AS claim").
		Select("client.email AS email, claim.link_id AS link_id, claim.inbound_id AS inbound_id").
		Joins("JOIN clients AS client ON client.id = claim.client_id").
		Scan(&rows).Error
	for _, row := range rows {
		key := hubKey(row.Email)
		anywhere, here := owners.theirs, owners.theirsHere
		if row.LinkId == linkID {
			anywhere, here = owners.mine, owners.mineHere
		}
		anywhere[key] = true
		if row.InboundId == inboundID {
			here[key] = true
		}
	}
	return owners, err
}

func hubSameCredential(protocol model.Protocol, a, b model.Client) bool {
	credential := rosterCredential(protocol, a)
	return credential != "" && credential == rosterCredential(protocol, b)
}

func hubEntryClient(entry any) (model.Client, error) {
	clients, err := hubEntryClients([]any{entry})
	if err != nil || len(clients) == 0 {
		return model.Client{}, err
	}
	return clients[0], nil
}

func hubEntryClients(entries []any) ([]model.Client, error) {
	settings, err := encodeSettings(map[string]any{"clients": entries})
	if err != nil {
		return nil, err
	}
	return ParseInboundSettingsClients(settings)
}

// apply merges the link's change into the stored settings and returns the names of
// the clients it leaves untouched, which the record sync must not rewrite.
func (e *hubEdit) apply(tx *gorm.DB, stored *model.Inbound) (string, map[string]struct{}, error) {
	var link model.HubLink
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&link, e.linkID).Error; err != nil {
		return "", nil, err
	}
	if !e.evict && link.State != model.HubLinkActive {
		return "", nil, ErrHubLinkInactive
	}
	if e.evict && link.State == model.HubLinkActive {
		return "", nil, errHubLinkBack
	}
	owners, err := loadHubNameOwners(tx, e.linkID, stored.Id)
	if err != nil {
		return "", nil, err
	}
	fields, ok := settingsObject(stored.Settings)
	if !ok {
		return "", nil, errors.New("inbound settings are not valid JSON")
	}
	storedEntries, _ := fields["clients"].([]any)

	pushed := make(map[string]any, len(e.push))
	var order []string
	for _, entry := range e.push {
		_, email := clientEntryEmail(entry)
		if key := hubKey(email); key != "" {
			if _, dup := pushed[key]; !dup {
				order = append(order, key)
			}
			pushed[key] = entry
		}
	}

	e.claim, e.refused, e.dropped = nil, nil, nil
	out := make([]any, 0, len(storedEntries)+len(pushed))
	retained := map[string]struct{}{}
	taken := map[string]bool{} // wireguard addresses already in use
	keep := func(entry any, email string) {
		out = append(out, entry)
		retained[strings.TrimSpace(email)] = struct{}{}
	}
	for _, entry := range storedEntries {
		_, email := clientEntryEmail(entry)
		key := hubKey(email)
		next, listed := pushed[key]
		delete(pushed, key)
		switch {
		case listed && owners.mine[key] && !owners.theirs[key]:
			out = append(out, next)
			e.claim = append(e.claim, key)
		case listed:
			client, err := hubEntryClient(next)
			if err != nil {
				return "", nil, err
			}
			current, err := hubEntryClient(entry)
			if err != nil {
				return "", nil, err
			}
			same := hubSameCredential(stored.Protocol, client, current)
			if same {
				e.claim = append(e.claim, key)
			} else {
				e.refuse(client, owners.refusal(key))
			}
			// The hub's own copy of the same client becomes the link's.
			if same && !owners.theirs[key] {
				out = append(out, next)
			} else {
				keep(entry, email)
			}
		case (e.evict || owners.mine[key]) && (e.remove[key] || e.roster && owners.mineHere[key]):
			// Another link on this inbound keeps the shared client alive.
			if owners.theirsHere[key] {
				keep(entry, email)
			} else {
				e.dropped = append(e.dropped, key)
			}
		default:
			keep(entry, email)
			if owners.mineHere[key] {
				e.claim = append(e.claim, key)
			}
		}
	}

	tunnel := stored.Protocol == model.WireGuard || stored.Protocol == model.AmneziaWG
	if tunnel {
		clients, err := hubEntryClients(out)
		if err != nil {
			return "", nil, err
		}
		for _, client := range clients {
			for _, address := range client.AllowedIPs {
				taken[address] = true
			}
		}
	}
	for _, key := range order {
		entry, left := pushed[key]
		if !left {
			continue
		}
		client, err := hubEntryClient(entry)
		if err != nil {
			return "", nil, err
		}
		accepted, err := e.accepts(tx, stored.Protocol, client, owners)
		if err != nil {
			return "", nil, err
		}
		reason := owners.refusal(key)
		if accepted && tunnel && slices.ContainsFunc(client.AllowedIPs, func(a string) bool { return taken[a] }) {
			accepted, reason = false, model.HubAddressInUse
		}
		if !accepted {
			e.refuse(client, reason)
			continue
		}
		for _, address := range client.AllowedIPs {
			taken[address] = true
		}
		out = append(out, entry)
		e.claim = append(e.claim, key)
	}
	fields["clients"] = out
	settings, err := encodeSettings(fields)
	return settings, retained, err
}

// refusal says who holds a name the link may not take.
func (o hubNameOwners) refusal(key string) string {
	if o.theirs[key] {
		return model.HubNameUsedByPanel
	}
	return model.HubNameUsedOnHub
}

func (e *hubEdit) refuse(client model.Client, reason string) {
	e.refused = append(e.refused, model.HubLinkConflict{Email: hubKey(client.Email), Reason: reason})
}

// accepts decides whether a name new to the inbound may be the link's.
func (e *hubEdit) accepts(tx *gorm.DB, protocol model.Protocol, client model.Client, owners hubNameOwners) (bool, error) {
	key := hubKey(client.Email)
	var record model.ClientRecord
	err := tx.Where("LOWER(email) = ?", key).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if owners.mine[key] && !owners.theirs[key] {
		return true, nil
	}
	return hubSameCredential(protocol, client, *record.ToClient()), nil
}

// record writes the claims and refusals in the transaction that changed membership.
func (e *hubEdit) record(tx *gorm.DB, inboundID int) ([]string, error) {
	if err := tx.Where("link_id = ? AND inbound_id = ?", e.linkID, inboundID).Delete(&model.HubLinkClient{}).Error; err != nil {
		return nil, err
	}
	for _, batch := range chunkStrings(e.claim, sqlInChunk) {
		var ids []int
		if err := tx.Model(&model.ClientRecord{}).Where("LOWER(email) IN ?", batch).Pluck("id", &ids).Error; err != nil {
			return nil, err
		}
		rows := make([]model.HubLinkClient, 0, len(ids))
		for _, id := range ids {
			rows = append(rows, model.HubLinkClient{LinkId: e.linkID, InboundId: inboundID, ClientId: id})
		}
		if len(rows) > 0 {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error; err != nil {
				return nil, err
			}
		}
	}
	for _, batch := range chunkStrings(append(slices.Clone(e.claim), e.dropped...), sqlInChunk) {
		if err := tx.Where("link_id = ? AND email IN ?", e.linkID, batch).Delete(&model.HubLinkConflict{}).Error; err != nil {
			return nil, err
		}
	}
	now := time.Now().UnixMilli()
	for _, row := range e.refused {
		row.LinkId, row.SeenAt = e.linkID, now
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
			return nil, err
		}
	}
	return deleteHubOrphanClients(tx, e.dropped)
}

// deleteHubOrphanClients removes the records a link's departure left with no inbound
// and no other owner, returning their names.
func deleteHubOrphanClients(tx *gorm.DB, names []string) ([]string, error) {
	var deleted []string
	for _, batch := range chunkStrings(names, sqlInChunk) {
		var records []model.ClientRecord
		if err := tx.Where("LOWER(email) IN ?", batch).Where(noClientMembership).
			Where("NOT EXISTS (SELECT 1 FROM hub_link_clients WHERE hub_link_clients.client_id = clients.id)").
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
