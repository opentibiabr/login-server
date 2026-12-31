package models

import (
	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/grpc/login_proto_messages"
)

type World struct {
	ID                         uint32 `json:"id" proto:"Id"`
	Name                       string `json:"name"`
	ExternalAddressProtected   string `json:"externaladdressprotected"`
	ExternalAddressUnprotected string `json:"externaladdressunprotected"`
	ExternalPortProtected      uint32 `json:"externalportprotected"`
	ExternalPortUnprotected    uint32 `json:"externalportunprotected"`
	Location                   string `json:"location"`
	AntiCheatProtection        bool   `json:"anticheatprotection"`
	PreviewState               uint32 `json:"previewstate"`
	PvpType                    uint32 `json:"pvptype"`
}

const defaultAntiCheatProtection = false

// LoadWorldsFromMessage converts the gRPC worlds to the JSON ones. additional are the worlds of WORLDS_FILE.
func LoadWorldsFromMessage(worldsMsg []*login_proto_messages.World, additional ...configs.World) []World {
	var worlds []World

	// The gRPC world message carries no PvP type: it comes from the configuration, like the other world defaults.
	pvpType := configs.GetServerPvpType()
	additionalPvpTypes := make(map[uint32]uint32, len(additional))
	for _, world := range additional {
		additionalPvpTypes[world.ID] = world.PvpType()
	}
	for _, worldMsg := range worldsMsg {
		world := *FromProtoConvertor(worldMsg, &World{}).(*World)
		world.AntiCheatProtection = defaultAntiCheatProtection
		world.PvpType = pvpType
		if additionalPvpType, found := additionalPvpTypes[worldMsg.GetId()]; found {
			world.PvpType = additionalPvpType
		}
		worlds = append(worlds, world)
	}

	return worlds
}

func BuildWorldsMessage(gameConfigs configs.GameServerConfigs) []*login_proto_messages.World {
	return []*login_proto_messages.World{buildWorldMessage(gameConfigs, configs.MainWorldID)}
}

// BuildAdditionalWorldMessage describes a world of WORLDS_FILE.
func BuildAdditionalWorldMessage(world configs.World) *login_proto_messages.World {
	return buildWorldMessage(configs.GameServerConfigs{
		IP:       world.IP,
		Port:     world.Port,
		Name:     world.Name,
		Location: world.Location,
	}, world.ID)
}

func buildWorldMessage(gameConfigs configs.GameServerConfigs, worldId uint32) *login_proto_messages.World {
	return &login_proto_messages.World{
		Id:                         worldId,
		ExternalAddress:            gameConfigs.IP,
		ExternalAddressProtected:   gameConfigs.IP,
		ExternalAddressUnprotected: gameConfigs.IP,
		ExternalPort:               uint32(gameConfigs.Port),
		ExternalPortProtected:      uint32(gameConfigs.Port),
		ExternalPortUnprotected:    uint32(gameConfigs.Port),
		Location:                   gameConfigs.Location,
		Name:                       gameConfigs.Name,
	}
}
