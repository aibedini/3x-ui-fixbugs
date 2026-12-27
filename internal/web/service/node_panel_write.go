package service

import (
	"context"
	"errors"
	"slices"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// clientHold is how one name stands between a panel and the others.
type clientHold struct {
	namesake
	mine, theirs bool
}

func (h clientHold) foreign() bool { return h.theirs && !h.mine }

func (s *NodePanelService) hold(panelID int, email string) (clientHold, error) {
	db := database.GetDB()
	var out clientHold
	var err error
	if out.namesake, err = lookupNamesake(db, nameKey(email)); err != nil || !out.found {
		return out, err
	}
	var panels []int
	if err := db.Model(&model.NodePanelClient{}).Where("client_id = ?", out.record.Id).
		Distinct("panel_id").Pluck("panel_id", &panels).Error; err != nil {
		return out, err
	}
	out.mine = slices.Contains(panels, panelID)
	out.theirs = len(panels) > 1 || len(panels) == 1 && !out.mine
	return out, nil
}

func (s *NodePanelService) refuse(panelID int, email, reason string) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		return saveConflicts(tx, panelID, []model.NodePanelConflict{{Email: nameKey(email), Reason: reason}})
	})
}

// ClientWrite is what a panel's single client write turned into.
type ClientWrite struct {
	// Done means nothing is left for the ordinary handler; Refused is why, if it was refused.
	Done    bool
	Refused string
	// Claim lists the inbounds to claim once the ordinary handler has written.
	Claim []int
}

// differsOn reports a credential that is not the stored one on any of the inbounds.
func differsOn(client model.Client, record *model.ClientRecord, inboundIDs []int) (bool, error) {
	var protocols []model.Protocol
	if err := database.GetDB().Model(&model.Inbound{}).Where("id IN ?", inboundIDs).
		Pluck("protocol", &protocols).Error; err != nil {
		return false, err
	}
	stored := *record.ToClient()
	return slices.ContainsFunc(protocols, func(p model.Protocol) bool {
		sent := rosterCredential(p, client)
		return sent != "" && rosterCredential(p, stored) != "" && sent != rosterCredential(p, stored)
	}), nil
}

func (s *NodePanelService) refusal(panelID int, email, reason string) (ClientWrite, error) {
	return ClientWrite{Done: true, Refused: reason}, s.refuse(panelID, email, reason)
}

// AdmitAdd decides a panel's new client. Another panel's client with the same
// secret is shared by attaching the stored one, never by rewriting it.
func (s *NodePanelService) AdmitAdd(panelID int, client model.Client, inboundIDs []int) (ClientWrite, bool, error) {
	pass := ClientWrite{Claim: inboundIDs}
	held, err := s.hold(panelID, client.Email)
	if err != nil || !held.found || held.mine && !held.theirs {
		return pass, false, err
	}
	differs, err := differsOn(client, &held.record, inboundIDs)
	if err != nil {
		return pass, false, err
	}
	switch {
	case held.theirs && differs:
		out, err := s.refusal(panelID, client.Email, model.NameUsedByPanel)
		return out, false, err
	case !held.theirs && held.attached && differs:
		out, err := s.refusal(panelID, client.Email, model.NameUsedOnNode)
		return out, false, err
	}
	current, err := s.clientService.GetInboundIdsForRecord(held.record.Id)
	if err != nil {
		return pass, false, err
	}
	missing := slices.DeleteFunc(slices.Clone(inboundIDs), func(id int) bool { return slices.Contains(current, id) })
	if !held.theirs && held.record.SubID == client.SubID {
		// Adding an unowned client where it already is says nothing about whose it is.
		if !held.mine {
			pass.Claim = missing
		}
		return pass, false, nil
	}
	var needRestart bool
	if len(missing) > 0 {
		if needRestart, err = s.clientService.Attach(&InboundService{}, held.record.Id, missing); err != nil {
			return pass, needRestart, err
		}
	}
	err = runSerializedTx(func(tx *gorm.DB) error {
		for _, id := range inboundIDs {
			if err := claimNames(tx, panelID, id, []string{nameKey(client.Email)}); err != nil {
				return err
			}
		}
		return tx.Where("panel_id = ? AND email = ?", panelID, nameKey(client.Email)).Delete(&model.NodePanelConflict{}).Error
	})
	return ClientWrite{Done: true}, needRestart, err
}

// Claim records the panel's claim on what the ordinary handler attached.
func (s *NodePanelService) Claim(panelID int, email string, inboundIDs []int) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		for _, id := range inboundIDs {
			if err := claimNames(tx, panelID, id, []string{nameKey(email)}); err != nil {
				return err
			}
		}
		return tx.Where("panel_id = ? AND email = ?", panelID, nameKey(email)).Delete(&model.NodePanelConflict{}).Error
	})
}

// AdmitUpdate decides a panel's edit: another panel's client is never rewritten.
func (s *NodePanelService) AdmitUpdate(panelID int, oldEmail string, client model.Client) (ClientWrite, error) {
	var pass ClientWrite
	held, err := s.hold(panelID, oldEmail)
	if err != nil || !held.found {
		return pass, err
	}
	var on []int
	if on, err = s.clientService.GetInboundIdsForRecord(held.record.Id); err != nil {
		return pass, err
	}
	differs, err := differsOn(client, &held.record, on)
	if err != nil {
		return pass, err
	}
	if held.theirs {
		if differs {
			return s.refusal(panelID, oldEmail, model.NameUsedByPanel)
		}
		return ClientWrite{Done: true}, nil
	}
	if !held.mine && differs {
		var declined int64
		if err := database.GetDB().Model(&model.NodePanelConflict{}).
			Where("panel_id = ? AND email = ?", panelID, nameKey(oldEmail)).Count(&declined).Error; err != nil {
			return pass, err
		}
		if declined > 0 {
			return ClientWrite{Done: true, Refused: model.NameUsedOnNode}, nil
		}
	}
	if client.Email == "" || nameKey(client.Email) == nameKey(oldEmail) {
		return pass, nil
	}
	other, err := s.hold(panelID, client.Email)
	switch {
	case err != nil || !other.found:
		return pass, err
	case other.foreign() || other.theirs:
		return s.refusal(panelID, client.Email, model.NameUsedByPanel)
	case !other.mine && other.attached:
		return s.refusal(panelID, client.Email, model.NameUsedOnNode)
	}
	return pass, nil
}

// Release drops the panel's hold on a client it deletes or detaches. handled is
// false when nobody else has the client, so the ordinary handler may remove it.
func (s *NodePanelService) Release(ctx context.Context, panelID int, email string, inboundIDs []int) (handled, needRestart bool, err error) {
	held, err := s.hold(panelID, email)
	if err != nil || !held.theirs {
		return false, false, err
	}
	if !held.mine {
		return true, false, nil
	}
	db := database.GetDB()
	var claimed []int
	query := db.Model(&model.NodePanelClient{}).Where("panel_id = ? AND client_id = ?", panelID, held.record.Id)
	if len(inboundIDs) > 0 {
		query = query.Where("inbound_id IN ?", inboundIDs)
	}
	if err := query.Order("inbound_id").Pluck("inbound_id", &claimed).Error; err != nil {
		return true, false, err
	}
	for _, id := range claimed {
		var others int64
		if err := db.Model(&model.NodePanelClient{}).Where("inbound_id = ? AND client_id = ? AND panel_id <> ?", id, held.record.Id, panelID).
			Count(&others).Error; err != nil {
			return true, needRestart, err
		}
		if others > 0 {
			err = db.Where("panel_id = ? AND inbound_id = ? AND client_id = ?", panelID, id, held.record.Id).
				Delete(&model.NodePanelClient{}).Error
		} else {
			var restart bool
			restart, err = s.removeFrom(ctx, panelID, id, map[string]bool{nameKey(email): true}, false)
			needRestart = needRestart || restart
		}
		if errors.Is(err, ErrPanelDisconnected) {
			err = nil
		}
		if err != nil {
			return true, needRestart, err
		}
		nodePushReceipt.Delete(id)
	}
	return true, needRestart, nil
}

// ReleaseInbound answers a panel deleting an inbound others still use: only its
// own clients leave it. handled is false when nobody else has a client there.
func (s *NodePanelService) ReleaseInbound(ctx context.Context, panelID, inboundID int) (handled, needRestart bool, err error) {
	db := database.GetDB()
	var others int64
	if err := db.Raw(`SELECT COUNT(*) FROM (
		SELECT panel_id FROM node_panel_clients WHERE inbound_id = ? AND panel_id <> ?
		UNION SELECT panel_id FROM node_panel_accounts WHERE inbound_id = ? AND panel_id <> ?) AS users`,
		inboundID, panelID, inboundID, panelID).Scan(&others).Error; err != nil || others == 0 {
		return false, false, err
	}
	var names []string
	if err := db.Table("node_panel_clients AS claim").Joins("JOIN clients AS client ON client.id = claim.client_id").
		Where("claim.panel_id = ? AND claim.inbound_id = ?", panelID, inboundID).Pluck("client.email", &names).Error; err != nil {
		return true, false, err
	}
	remove := make(map[string]bool, len(names))
	for _, name := range names {
		remove[nameKey(name)] = true
	}
	if needRestart, err = s.cutInbound(ctx, inboundID, &panelMerge{panelID: panelID, remove: remove, accountsToo: true}); err != nil {
		return true, needRestart, err
	}
	// Left listed, the panel would adopt it again and the delete would never stick.
	return true, needRestart, runSerializedTx(func(tx *gorm.DB) error {
		return tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&model.NodePanelHiddenInbound{PanelId: panelID, InboundId: inboundID}).Error
	})
}

// Writable keeps the names a panel's reset or report may touch.
func (s *NodePanelService) Writable(panelID int, emails []string) ([]string, error) {
	view, err := s.View(panelID)
	if err != nil {
		return nil, err
	}
	return view.Emails(emails), nil
}
