package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/gorm"
)

// edit runs one link change through the ordinary inbound update, so the running
// core and nodes learn of it the same way as of any other edit.
func (s *HubService) edit(ctx context.Context, inboundID int, edit *hubEdit) (*model.Inbound, bool, error) {
	inbounds := &InboundService{FromNodeSync: true, hub: edit}
	stored, err := inbounds.GetInbound(inboundID)
	if err != nil {
		return nil, false, err
	}
	next := *stored
	return inbounds.UpdateInboundContext(ctx, &next)
}

// ReplaceRoster makes the pushed clients the link's whole roster on the inbound.
func (s *HubService) ReplaceRoster(ctx context.Context, linkID, inboundID int, settings string) (*model.Inbound, bool, error) {
	fields, ok := settingsObject(settings)
	if !ok {
		return nil, false, errors.New("inbound settings are not valid JSON")
	}
	entries, _ := fields["clients"].([]any)
	return s.edit(ctx, inboundID, &hubEdit{linkID: linkID, roster: true, push: entries})
}

// claimedInbounds lists the inbounds on which the link claims any of the names.
func claimedInbounds(linkID int, names ...string) ([]int, error) {
	query := database.GetDB().Table("hub_link_clients AS claim").
		Joins("JOIN clients AS client ON client.id = claim.client_id").
		Where("claim.link_id = ?", linkID)
	if len(names) > 0 {
		keys := make([]string, len(names))
		for i, name := range names {
			keys[i] = hubKey(name)
		}
		query = query.Where("LOWER(client.email) IN ?", keys)
	}
	var ids []int
	err := query.Distinct("claim.inbound_id").Order("claim.inbound_id").Pluck("claim.inbound_id", &ids).Error
	return ids, err
}

// UpsertClient writes one client of the link to the inbounds. A non-empty oldEmail
// replaces that client, and is a no-op unless the link has it. A refusal returns its reason.
func (s *HubService) UpsertClient(ctx context.Context, linkID int, client model.Client, oldEmail string, inboundIDs []int) (needRestart bool, reason string, err error) {
	if oldEmail != "" {
		owned, err := claimedInbounds(linkID, oldEmail)
		if err != nil || len(owned) == 0 {
			return false, "", err
		}
		if len(inboundIDs) == 0 {
			inboundIDs = owned
		}
	}
	raw, err := json.Marshal(client)
	if err != nil {
		return false, "", err
	}
	var entry any
	if err := json.Unmarshal(raw, &entry); err != nil {
		return false, "", err
	}
	for _, inboundID := range inboundIDs {
		edit := &hubEdit{linkID: linkID, push: []any{entry}}
		if oldEmail != "" && hubKey(oldEmail) != hubKey(client.Email) {
			edit.remove = map[string]bool{hubKey(oldEmail): true}
		}
		_, restart, err := s.edit(ctx, inboundID, edit)
		needRestart = needRestart || restart
		if err != nil {
			return needRestart, "", err
		}
		if len(edit.refused) > 0 {
			reason = edit.refused[0].Reason
		}
	}
	return needRestart, reason, nil
}

// RemoveClients takes the link's claim off the names on the inbounds (all when nil);
// a client another link still claims stays.
func (s *HubService) RemoveClients(ctx context.Context, linkID int, emails []string, inboundIDs []int) (bool, error) {
	if len(emails) == 0 {
		return false, nil
	}
	remove := map[string]bool{}
	for _, email := range emails {
		remove[hubKey(email)] = true
	}
	claimed, err := claimedInbounds(linkID, emails...)
	if err != nil {
		return false, err
	}
	var needRestart bool
	for _, inboundID := range claimed {
		if inboundIDs != nil && !slices.Contains(inboundIDs, inboundID) {
			continue
		}
		_, restart, err := s.edit(ctx, inboundID, &hubEdit{linkID: linkID, remove: remove})
		needRestart = needRestart || restart
		if err != nil {
			return needRestart, err
		}
	}
	return needRestart, nil
}

// evict removes every client only this link put here, from every inbound it is on.
func (s *HubService) evict(ctx context.Context, linkID int) (int, bool, error) {
	db := database.GetDB()
	var claims []struct {
		Email     string
		ClientId  int
		InboundId int
		Shared    bool
	}
	if err := db.Raw(`SELECT client.email AS email, claim.client_id AS client_id, claim.inbound_id AS inbound_id,
			EXISTS (SELECT 1 FROM hub_link_clients AS other
				WHERE other.client_id = claim.client_id AND other.link_id <> claim.link_id) AS shared
		FROM hub_link_clients AS claim JOIN clients AS client ON client.id = claim.client_id
		WHERE claim.link_id = ?`, linkID).Scan(&claims).Error; err != nil {
		return 0, false, err
	}
	targets := map[int]map[string]bool{}
	mark := func(inboundID int, email string) {
		if targets[inboundID] == nil {
			targets[inboundID] = map[string]bool{}
		}
		targets[inboundID][hubKey(email)] = true
	}
	exclusive := map[int]string{}
	for _, claim := range claims {
		mark(claim.InboundId, claim.Email)
		if !claim.Shared {
			exclusive[claim.ClientId] = claim.Email
		}
	}
	// A client only this link put here also leaves inbounds it was added to by hand.
	for _, batch := range chunkInts(slices.Collect(maps.Keys(exclusive)), sqlInChunk) {
		var memberships []model.ClientInbound
		if err := db.Where("client_id IN ?", batch).Find(&memberships).Error; err != nil {
			return 0, false, err
		}
		for _, membership := range memberships {
			mark(membership.InboundId, exclusive[membership.ClientId])
		}
	}
	var needRestart bool
	for _, inboundID := range slices.Sorted(maps.Keys(targets)) {
		_, restart, err := s.edit(ctx, inboundID, &hubEdit{linkID: linkID, evict: true, remove: targets[inboundID]})
		needRestart = needRestart || restart
		if errors.Is(err, errHubLinkBack) {
			return len(exclusive), needRestart, nil
		}
		if err != nil {
			return 0, needRestart, err
		}
	}
	err := runSerializedTx(func(tx *gorm.DB) error {
		link, err := s.link(tx, linkID)
		if err != nil || link.State == model.HubLinkActive {
			return err
		}
		for _, row := range []any{&model.HubLinkClient{}, &model.HubLinkConflict{}} {
			if err := tx.Where("link_id = ?", linkID).Delete(row).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return len(exclusive), needRestart, err
}

// OwnEmails keeps the names the link claims, in their given order.
func (s *HubService) OwnEmails(linkID int, emails []string) ([]string, error) {
	view, err := s.View(linkID)
	if err != nil {
		return nil, err
	}
	return view.Emails(emails), nil
}

// ResetTraffic zeroes the counters of the link's own clients among emails.
func (s *HubService) ResetTraffic(linkID int, emails []string) (bool, error) {
	own, err := s.OwnEmails(linkID, emails)
	if err != nil || len(own) == 0 {
		return false, err
	}
	_, needRestart, err := s.clientService.BulkResetTrafficWithRestart(&InboundService{}, own)
	return needRestart, err
}
