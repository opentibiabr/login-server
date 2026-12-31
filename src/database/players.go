package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/grpc/login_proto_messages"
	"github.com/opentibiabr/login-server/src/serviceerrors"
)

// LoadPlayers loads the characters of the account in the main world.
func LoadPlayers(db *sql.DB, acc *Account) ([]*login_proto_messages.Character, error) {
	return loadWorldPlayers(context.Background(), db, acc, configs.World{ID: configs.MainWorldID})
}

// LoadWorldPlayers loads the characters of the account in an additional world, from the schema of that world.
func LoadWorldPlayers(ctx context.Context, db *sql.DB, acc *Account, world configs.World) ([]*login_proto_messages.Character, error) {
	return loadWorldPlayers(ctx, db, acc, world)
}

func loadWorldPlayers(ctx context.Context, db *sql.DB, acc *Account, world configs.World) ([]*login_proto_messages.Character, error) {
	if db == nil {
		return nil, serviceerrors.LoginService(
			serviceerrors.CodeDatabaseUnavailable,
			"DATABASE_UNAVAILABLE",
			errors.New("database connection is nil"),
		)
	}
	if acc == nil {
		return nil, serviceerrors.LoginService(
			serviceerrors.CodeCharacterListLoadFailed,
			"CHARACTER_LIST_LOAD_FAILED",
			errors.New("account is nil"),
		)
	}

	var players []*login_proto_messages.Character

	statement := fmt.Sprintf(
		`SELECT id, name, level, sex, vocation, looktype, lookhead, lookbody, looklegs,
			lookfeet, lookaddons, lastlogin from %s where account_id = "%d"`,
		worldTable(world, "players"), acc.ID,
	)

	rows, err := db.QueryContext(ctx, statement)
	if err != nil {
		return nil, serviceerrors.LoginService(
			serviceerrors.CodeCharacterListLoadFailed,
			"CHARACTER_LIST_LOAD_FAILED",
			err,
		)
	}

	defer rows.Close()

	vocations := configs.GetServerVocations()
	for rows.Next() {
		player := login_proto_messages.Character{
			WorldId: world.ID,
			Info:    &login_proto_messages.CharacterInfo{},
			Outfit:  &login_proto_messages.CharacterOutfit{},
		}

		var vocation int

		err := rows.Scan(
			&player.CharacterId, &player.Info.Name, &player.Info.Level, &player.Info.Sex, &vocation,
			&player.Outfit.LookType, &player.Outfit.LookHead, &player.Outfit.LookBody,
			&player.Outfit.LookLegs, &player.Outfit.LookFeet, &player.Outfit.Addons,
			&player.Info.LastLogin,
		)

		if err != nil {
			return nil, serviceerrors.LoginService(
				serviceerrors.CodeCharacterListLoadFailed,
				"CHARACTER_LIST_LOAD_FAILED",
				err,
			)
		}

		if acc.LastLogin < player.Info.LastLogin {
			acc.LastLogin = player.Info.LastLogin
		}

		if vocation < len(vocations) {
			player.Info.Vocation = vocations[vocation]
		}

		players = append(players, &player)
	}

	if err := rows.Err(); err != nil {
		return nil, serviceerrors.LoginService(
			serviceerrors.CodeCharacterListLoadFailed,
			"CHARACTER_LIST_LOAD_FAILED",
			err,
		)
	}

	return players, nil
}
