package model

// Node panel states. A disconnected panel was cut off by this server's admin.
const (
	NodePanelActive       = "active"
	NodePanelDisconnected = "disconnected"
)

// NodePanel is a panel that has this server as one of its nodes, known by its GUID.
type NodePanel struct {
	Id   int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Guid string `json:"-" gorm:"uniqueIndex;not null"`
	Name string `json:"name" gorm:"not null" example:"office-panel"`
	// Renamed marks a name the admin chose, which the panel is then told.
	Renamed bool   `json:"-"`
	Address string `json:"address" example:"192.0.2.10"`
	State   string `json:"state" gorm:"not null" example:"active"`
	// Epoch rises on every reconnect; DeclaredEpoch is the last the panel declared its clients in.
	Epoch         int   `json:"-" gorm:"not null"`
	DeclaredEpoch int   `json:"-" gorm:"not null;default:0"`
	LastSeenAt    int64 `json:"lastSeenAt" example:"1767225600000"`
	CreatedAt     int64 `json:"createdAt" gorm:"autoCreateTime:milli" example:"1767225600000"`
}

// NodePanelClient records that a panel has this client on this inbound.
type NodePanelClient struct {
	PanelId   int `gorm:"primaryKey;autoIncrement:false"`
	InboundId int `gorm:"primaryKey;autoIncrement:false;index:idx_node_panel_clients_member,priority:1"`
	ClientId  int `gorm:"primaryKey;autoIncrement:false;index:idx_node_panel_clients_member,priority:2"`
}

// NodePanelAccount records that a panel added this account to a proxy inbound.
type NodePanelAccount struct {
	PanelId   int    `gorm:"primaryKey;autoIncrement:false"`
	InboundId int    `gorm:"primaryKey;autoIncrement:false"`
	User      string `gorm:"primaryKey;column:account_user"`
}

// NodePanelHiddenInbound is an inbound a panel deleted while others still use it.
type NodePanelHiddenInbound struct {
	PanelId   int `gorm:"primaryKey;autoIncrement:false"`
	InboundId int `gorm:"primaryKey;autoIncrement:false"`
}

// Why a node refused a panel's client.
const (
	NameUsedByPanel = "name_used_by_panel"
	NameUsedOnNode  = "name_used_on_node"
	AddressInUse    = "address_in_use"
)

// NodePanelConflict is a client this server refused from a panel.
type NodePanelConflict struct {
	PanelId int    `json:"-" gorm:"primaryKey;autoIncrement:false"`
	Email   string `json:"email" gorm:"primaryKey" example:"alice"`
	Reason  string `json:"reason" example:"name_used_by_panel"`
	SeenAt  int64  `json:"seenAt" example:"1767225600000"`
}

// NodeClientRefusal is one of this panel's clients that the node NodeId refused.
type NodeClientRefusal struct {
	NodeId   int    `json:"nodeId" gorm:"primaryKey;autoIncrement:false" example:"1"`
	ClientId int    `json:"clientId" gorm:"primaryKey;autoIncrement:false" example:"7"`
	Email    string `json:"email" example:"alice"`
	Reason   string `json:"reason" example:"name_used_by_panel"`
	// Credential is a digest of the refused name and secrets; a change earns a retry.
	Credential string `json:"-"`
	InboundIds []int  `json:"-" gorm:"serializer:json"`
	SeenAt     int64  `json:"seenAt" example:"1767225600000"`
}
