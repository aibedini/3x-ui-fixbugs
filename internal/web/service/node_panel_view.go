package service

import (
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// PanelView hides from one panel the clients only other panels have: the one
// place its answers are filtered.
type PanelView struct {
	hidden   map[string]bool
	accounts map[int]map[string]bool
	inbounds map[int]bool
}

// View returns the panel's filter, or nil when nothing here is hidden from it.
func (s *NodePanelService) View(panelID int) (*PanelView, error) {
	var rows []struct {
		Email   string
		PanelId int
	}
	err := database.GetDB().Table("node_panel_clients AS claim").
		Select("client.email AS email, claim.panel_id AS panel_id").
		Joins("JOIN clients AS client ON client.id = claim.client_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	mine, hidden := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		if row.PanelId == panelID {
			mine[nameKey(row.Email)] = true
		} else {
			hidden[nameKey(row.Email)] = true
		}
	}
	for key := range mine {
		delete(hidden, key)
	}
	view := &PanelView{hidden: hidden, accounts: map[int]map[string]bool{}, inbounds: map[int]bool{}}
	var accounts []model.NodePanelAccount
	if err := database.GetDB().Find(&accounts).Error; err != nil {
		return nil, err
	}
	for _, row := range accounts {
		if row.PanelId != panelID {
			if view.accounts[row.InboundId] == nil {
				view.accounts[row.InboundId] = map[string]bool{}
			}
			view.accounts[row.InboundId][row.User] = true
		}
	}
	for _, row := range accounts {
		if row.PanelId == panelID {
			delete(view.accounts[row.InboundId], row.User)
		}
	}
	for id, users := range view.accounts {
		if len(users) == 0 {
			delete(view.accounts, id)
		}
	}
	var deleted []int
	if err := database.GetDB().Model(&model.NodePanelHiddenInbound{}).Where("panel_id = ?", panelID).
		Pluck("inbound_id", &deleted).Error; err != nil {
		return nil, err
	}
	for _, id := range deleted {
		view.inbounds[id] = true
	}
	if len(view.hidden) == 0 && len(view.accounts) == 0 && len(view.inbounds) == 0 {
		return nil, nil
	}
	return view, nil
}

// HasInbound reports whether the panel is told about the inbound at all.
func (v *PanelView) HasInbound(id int) bool { return v == nil || !v.inbounds[id] }

// Has reports whether the panel may see the name.
func (v *PanelView) Has(email string) bool { return v == nil || !v.hidden[nameKey(email)] }

// Inbound returns a copy without the hidden clients; totals stay real.
func (v *PanelView) Inbound(in *model.Inbound) (*model.Inbound, error) {
	out := *in
	if fields, ok := settingsObject(in.Settings); ok {
		if entries, ok := fields["clients"].([]any); ok {
			kept := []any{}
			for _, entry := range entries {
				if _, email := clientEntryEmail(entry); v.Has(email) {
					kept = append(kept, entry)
				}
			}
			fields["clients"] = kept
		}
		if entries, ok := fields["accounts"].([]any); ok && v.accounts[in.Id] != nil {
			kept := []any{}
			for _, entry := range entries {
				if !v.accounts[in.Id][accountName(entry)] {
					kept = append(kept, entry)
				}
			}
			fields["accounts"] = kept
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
func (v *PanelView) Inbounds(in []*model.Inbound) ([]*model.Inbound, error) {
	out := make([]*model.Inbound, 0, len(in))
	for _, inbound := range in {
		if !v.HasInbound(inbound.Id) {
			continue
		}
		filtered, err := v.Inbound(inbound)
		if err != nil {
			return nil, err
		}
		out = append(out, filtered)
	}
	return out, nil
}

// Emails keeps the names the panel may see.
func (v *PanelView) Emails(emails []string) []string {
	out := []string{}
	for _, email := range emails {
		if v.Has(email) {
			out = append(out, email)
		}
	}
	return out
}

// EmailsByGuid keeps the visible names under each server.
func (v *PanelView) EmailsByGuid(byGuid map[string][]string) map[string][]string {
	out := map[string][]string{}
	for guid, emails := range byGuid {
		if own := v.Emails(emails); len(own) > 0 {
			out[guid] = own
		}
	}
	return out
}

// VisibleEntries keeps the map entries keyed by names the panel may see.
func VisibleEntries[T any](v *PanelView, byEmail map[string]T) map[string]T {
	out := map[string]T{}
	for email, value := range byEmail {
		if v.Has(email) {
			out[email] = value
		}
	}
	return out
}
