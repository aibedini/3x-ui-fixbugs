package service

import (
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// HubView is what one link may see: the only place its answers are filtered.
type HubView struct {
	emails    map[string]bool
	byInbound map[int]map[string]bool
}

// View loads the link's claims.
func (s *HubService) View(linkID int) (*HubView, error) {
	var rows []struct {
		Email     string
		InboundId int
	}
	err := database.GetDB().Table("hub_link_clients AS claim").
		Select("client.email AS email, claim.inbound_id AS inbound_id").
		Joins("JOIN clients AS client ON client.id = claim.client_id").
		Where("claim.link_id = ?", linkID).Scan(&rows).Error
	view := &HubView{emails: map[string]bool{}, byInbound: map[int]map[string]bool{}}
	for _, row := range rows {
		key := hubKey(row.Email)
		view.emails[key] = true
		if view.byInbound[row.InboundId] == nil {
			view.byInbound[row.InboundId] = map[string]bool{}
		}
		view.byInbound[row.InboundId][key] = true
	}
	return view, err
}

// Has reports whether the name is one of the link's clients.
func (v *HubView) Has(email string) bool { return v.emails[hubKey(email)] }

// Inbound returns a copy that carries only the link's clients; totals stay real.
func (v *HubView) Inbound(in *model.Inbound) (*model.Inbound, error) {
	out := *in
	fields, ok := settingsObject(in.Settings)
	if !ok {
		out.Settings = "{}"
	} else {
		entries, _ := fields["clients"].([]any)
		own := v.byInbound[in.Id]
		kept := []any{}
		for _, entry := range entries {
			if _, email := clientEntryEmail(entry); own[hubKey(email)] {
				kept = append(kept, entry)
			}
		}
		// Proxy accounts belong to the hub and no link has a claim on them.
		if _, ok := fields["accounts"]; ok {
			fields["accounts"] = []any{}
		}
		if _, ok := fields["clients"]; ok {
			fields["clients"] = kept
		}
		settings, err := encodeSettings(fields)
		if err != nil {
			return nil, err
		}
		out.Settings = settings
	}
	out.ClientStats = make([]xray.ClientTraffic, 0, len(in.ClientStats))
	for _, stat := range in.ClientStats {
		if v.Has(stat.Email) {
			out.ClientStats = append(out.ClientStats, stat)
		}
	}
	return &out, nil
}

// Inbounds filters a whole list.
func (v *HubView) Inbounds(in []*model.Inbound) ([]*model.Inbound, error) {
	out := make([]*model.Inbound, 0, len(in))
	for _, inbound := range in {
		filtered, err := v.Inbound(inbound)
		if err != nil {
			return nil, err
		}
		out = append(out, filtered)
	}
	return out, nil
}

// Emails keeps the link's names.
func (v *HubView) Emails(emails []string) []string {
	out := []string{}
	for _, email := range emails {
		if v.Has(email) {
			out = append(out, email)
		}
	}
	return out
}

// EmailsByGuid keeps the link's names under each panel.
func (v *HubView) EmailsByGuid(byGuid map[string][]string) map[string][]string {
	out := map[string][]string{}
	for guid, emails := range byGuid {
		if own := v.Emails(emails); len(own) > 0 {
			out[guid] = own
		}
	}
	return out
}

// HubOwnEntries keeps the map entries keyed by the link's names.
func HubOwnEntries[T any](v *HubView, byEmail map[string]T) map[string]T {
	out := map[string]T{}
	for email, value := range byEmail {
		if v.Has(email) {
			out[email] = value
		}
	}
	return out
}

// ActiveInbounds keeps the tags of inbounds where the link has clients.
func (v *HubView) ActiveInbounds(byGuid map[string][]string) (map[string][]string, error) {
	ids := make([]int, 0, len(v.byInbound))
	for id := range v.byInbound {
		ids = append(ids, id)
	}
	var tags []string
	if err := database.GetDB().Model(&model.Inbound{}).Where("id IN ?", ids).Pluck("tag", &tags).Error; err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, tag := range tags {
		own[tag] = true
	}
	out := map[string][]string{}
	for guid, active := range byGuid {
		for _, tag := range active {
			if own[tag] {
				out[guid] = append(out[guid], tag)
			}
		}
	}
	return out, nil
}
