package service

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/gorm"
)

// Proxy inbounds serve accounts instead of clients; a panel owns those it added.

func isProxyProtocol(protocol model.Protocol) bool {
	return protocol == model.Mixed || protocol == model.HTTP
}

// sharedEntry is the stored client as a settings entry, with the inbound's own flow.
func sharedEntry(record model.Client, flow string) (map[string]any, error) {
	record.Flow = flow
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	var entry map[string]any
	return entry, json.Unmarshal(raw, &entry)
}

func accountName(entry any) string {
	fields, _ := entry.(map[string]any)
	name, _ := fields["user"].(string)
	return name
}

func accountClaims(tx *gorm.DB, panelID, inboundID int) (mine, theirs map[string]bool, err error) {
	var rows []model.NodePanelAccount
	mine, theirs = map[string]bool{}, map[string]bool{}
	err = tx.Where("inbound_id = ?", inboundID).Find(&rows).Error
	for _, row := range rows {
		if row.PanelId == panelID {
			mine[row.User] = true
		} else {
			theirs[row.User] = true
		}
	}
	return mine, theirs, err
}

// mergeAccounts applies the client ownership rules to a proxy inbound's accounts.
func (m *panelMerge) mergeAccounts(tx *gorm.DB, stored *model.Inbound, fields map[string]any) error {
	m.accounts, m.accountsRead = nil, isProxyProtocol(stored.Protocol)
	if !m.accountsRead {
		return nil
	}
	mine, theirs, err := accountClaims(tx, m.panelID, stored.Id)
	if err != nil {
		return err
	}
	storedFields, _ := settingsObject(stored.Settings)
	storedEntries, _ := storedFields["accounts"].([]any)
	held := map[string]any{}
	for _, entry := range storedEntries {
		held[accountName(entry)] = entry
	}
	entries, _ := fields["accounts"].([]any)
	listed := map[string]bool{}
	out := []any{}
	claimed := map[string]bool{}
	for _, entry := range entries {
		name := accountName(entry)
		listed[name] = true
		current, here := held[name]
		switch {
		case theirs[name]:
			// Stored stays; sending the same password makes it this panel's too.
			if here {
				if mine[name] || m.declared && samePassword(entry, current) {
					claimed[name] = true
				}
				entry = current
			}
		case !here || mine[name]:
			claimed[name] = true
		}
		out = append(out, entry)
	}
	for _, entry := range storedEntries {
		if name := accountName(entry); theirs[name] && !listed[name] {
			out = append(out, entry)
		}
	}
	m.accounts = slices.Sorted(maps.Keys(claimed))
	fields["accounts"] = out
	return nil
}

func samePassword(a, b any) bool {
	x, _ := a.(map[string]any)
	y, _ := b.(map[string]any)
	return x["pass"] == y["pass"]
}

// cutAccounts drops the accounts only this panel has.
func (m *panelMerge) cutAccounts(tx *gorm.DB, stored *model.Inbound, fields map[string]any) error {
	m.accounts, m.accountsRead = nil, isProxyProtocol(stored.Protocol)
	if !m.accountsRead {
		return nil
	}
	mine, theirs, err := accountClaims(tx, m.panelID, stored.Id)
	if err != nil {
		return err
	}
	entries, _ := fields["accounts"].([]any)
	out := []any{}
	for _, entry := range entries {
		if name := accountName(entry); !mine[name] || theirs[name] {
			out = append(out, entry)
		}
	}
	fields["accounts"] = out
	return nil
}

func (m *panelMerge) saveAccounts(tx *gorm.DB, inboundID int) error {
	if !m.accountsRead {
		return nil
	}
	if err := tx.Where("panel_id = ? AND inbound_id = ?", m.panelID, inboundID).Delete(&model.NodePanelAccount{}).Error; err != nil {
		return err
	}
	for _, name := range m.accounts {
		if err := tx.Create(&model.NodePanelAccount{PanelId: m.panelID, InboundId: inboundID, User: name}).Error; err != nil {
			return err
		}
	}
	return nil
}
