package service

import (
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"

	"gorm.io/gorm"
)

// Declare claims the clients a panel says are its own, where the secret matches.
func (s *NodePanelService) Declare(panelID int, declare *runtime.PanelDeclare) error {
	var claimed []int
	err := runSerializedTx(func(tx *gorm.DB) error {
		claimed = nil
		merge := &panelMerge{panelID: panelID}
		if err := merge.lock(tx); err != nil {
			return err
		}
		panel, err := s.get(tx, panelID)
		if err != nil {
			return err
		}
		if declare.Epoch != panel.Epoch {
			return common.NewError("the panel declared for an old connection")
		}
		var inbounds []model.Inbound
		if err := tx.Select("id", "tag", "protocol").Where("node_id IS NULL").Find(&inbounds).Error; err != nil {
			return err
		}
		byTag := make(map[string]model.Inbound, len(inbounds))
		for _, inbound := range inbounds {
			byTag[inbound.Tag] = inbound
		}
		claims, err := loadPanelClaims(tx, panelID, 0)
		if err != nil {
			return err
		}
		names := map[int][]string{}
		var conflicts []model.NodePanelConflict
		for _, client := range declare.Clients {
			key := nameKey(client.Email)
			held, err := lookupNamesake(tx, key)
			if err != nil {
				return err
			}
			if !held.found || !held.attached {
				continue
			}
			stored := *held.record.ToClient()
			for _, on := range client.Inbounds {
				inbound, ok := byTag[on.Tag]
				if !ok {
					continue
				}
				if runtime.CredentialDigest(rosterCredential(inbound.Protocol, stored)) == on.Credential {
					names[inbound.Id] = append(names[inbound.Id], key)
					continue
				}
				reason := model.NameUsedOnNode
				if claims.theirs[key] {
					reason = model.NameUsedByPanel
				}
				conflicts = append(conflicts, model.NodePanelConflict{Email: key, Reason: reason})
			}
		}
		for inboundID, keys := range names {
			if err := claimNames(tx, panelID, inboundID, keys); err != nil {
				return err
			}
			claimed = append(claimed, inboundID)
		}
		if err := saveConflicts(tx, panelID, conflicts); err != nil {
			return err
		}
		return tx.Model(panel).Update("declared_epoch", declare.Epoch).Error
	})
	for _, id := range claimed {
		nodePushReceipt.Delete(id)
	}
	return err
}
