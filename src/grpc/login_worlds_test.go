package grpc_login_server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/database"
	"github.com/opentibiabr/login-server/src/grpc/login_proto_messages"
	"github.com/opentibiabr/login-server/src/serviceerrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func additionalWorldsFixture() []configs.World {
	return []configs.World{
		{ID: 1, Name: "Second", IP: "10.0.0.2", Port: 7272, Location: "BRA", Database: "canary_w2", WorldType: "no-pvp"},
		{ID: 2, Name: "Third", IP: "10.0.0.3", Port: 7372, Location: "USA", Database: "canary_w3", WorldType: "pvp"},
	}
}

func TestLoginListsTheCharactersOfEveryWorld(t *testing.T) {
	owned := ownedCharacterRows().AddRow(7, "Main Knight", 100, 1, 4, 128, 1, 2, 3, 4, 0, 1700000000)
	server, mock, in := spyLoginFixture(t, 1, owned, true)
	server.Worlds = additionalWorldsFixture()
	mock.MatchExpectationsInOrder(false)
	mock.ExpectQuery("from `canary_w2`.players where account_id = \"42\"").
		WillReturnRows(ownedCharacterRows().AddRow(100000001, "Second Druid", 8, 0, 2, 136, 1, 2, 3, 4, 0, 1800000000)).RowsWillBeClosed()
	mock.ExpectQuery("from `canary_w3`.players where account_id = \"42\"").WillReturnError(errors.New("schema under maintenance"))
	expectSpyNormalSession(mock)

	response, err := server.Login(context.Background(), in)
	require.NoError(t, err)
	require.Nil(t, response.GetError())

	characters := response.GetPlayData().GetCharacters()
	require.Len(t, characters, 2)
	assert.Equal(t, "Main Knight", characters[0].GetInfo().GetName())
	assert.Equal(t, uint32(0), characters[0].GetWorldId())
	assert.Equal(t, "Second Druid", characters[1].GetInfo().GetName())
	assert.Equal(t, uint32(1), characters[1].GetWorldId())
	assert.Equal(t, uint32(100000001), characters[1].GetCharacterId())

	// The world that cannot be read is left out; the others stay available.
	worlds := response.GetPlayData().GetWorlds()
	require.Len(t, worlds, 2)
	assert.Equal(t, uint32(0), worlds[0].GetId())
	assert.Equal(t, uint32(1), worlds[1].GetId())
	assert.Equal(t, "Second", worlds[1].GetName())
	assert.Equal(t, "10.0.0.2", worlds[1].GetExternalAddress())
	assert.Equal(t, uint32(7272), worlds[1].GetExternalPort())
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLivestreamLoginListsTheCastersOfEveryWorld(t *testing.T) {
	t.Setenv("VOCATIONS", "None,Sorcerer,Druid,Paladin,Knight")
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery("FROM players p INNER JOIN active_livestream_casters lc").WillReturnRows(sqlmock.NewRows(livestreamCasterColumns()))
	mock.ExpectQuery("FROM `canary_w2`.players p INNER JOIN `canary_w2`.active_livestream_casters lc").
		WillReturnRows(sqlmock.NewRows(livestreamCasterColumns()).AddRow("Second Caster", 50, 1, 4, 128, 1, 2, 3, 4, 0, 1))

	response, err := (&GrpcServer{DB: db, Worlds: additionalWorldsFixture()[:1]}).Login(context.Background(), &login_proto_messages.LoginRequest{Email: "@livestream"})
	require.NoError(t, err)
	require.Nil(t, response.GetError())
	require.Len(t, response.GetPlayData().GetCharacters(), 1)
	assert.Equal(t, uint32(1), response.GetPlayData().GetCharacters()[0].GetWorldId())
	assert.Len(t, response.GetPlayData().GetWorlds(), 2)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLoginLeavesOutAWorldThatDoesNotAnswer(t *testing.T) {
	previous := database.WorldTimeout
	database.WorldTimeout = 50 * time.Millisecond
	t.Cleanup(func() { database.WorldTimeout = previous })
	server, mock, in := spyLoginFixture(t, 1, ownedCharacterRows().AddRow(7, "Main Knight", 100, 1, 4, 128, 1, 2, 3, 4, 0, 1700000000), true)
	server.Worlds = additionalWorldsFixture()[:1]
	mock.MatchExpectationsInOrder(false)
	mock.ExpectQuery("from `canary_w2`.players where account_id = \"42\"").WillDelayFor(time.Minute).WillReturnRows(ownedCharacterRows())
	expectSpyNormalSession(mock)

	response, err := server.Login(context.Background(), in)
	require.NoError(t, err)
	require.Nil(t, response.GetError())
	assert.Len(t, response.GetPlayData().GetCharacters(), 1)
	assert.Len(t, response.GetPlayData().GetWorlds(), 1)
}

func TestLoginRequiresAnAuthenticatorForStaffOfAnotherWorld(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	in := &login_proto_messages.LoginRequest{Email: "staff@example.invalid", Password: "fixture-password"}
	expectAccountCredentials(mock, in, 42, 1)
	mock.ExpectQuery("from players where account_id = \"42\"").WillReturnRows(ownedCharacterRows())
	mock.ExpectQuery("from `canary_w2`.players where account_id = \"42\"").
		WillReturnRows(ownedCharacterRows().AddRow(10000001, "Second Gamemaster", 8, 0, 2, 136, 1, 2, 3, 4, 0, 1800000000))
	mock.ExpectQuery("FROM account_authenticators").WithArgs(uint32(42)).WillReturnRows(sqlmock.NewRows([]string{"secret_encrypted"}))
	mock.ExpectQuery("SELECT 1 FROM players").WillReturnRows(sqlmock.NewRows([]string{"1"}))
	mock.ExpectQuery("SELECT 1 FROM `canary_w2`.players").WillReturnRows(sqlmock.NewRows([]string{"1"}).AddRow(1))

	response, err := (&GrpcServer{DB: db, Worlds: additionalWorldsFixture()[:1]}).Login(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, uint32(serviceerrors.StaffAuthenticatorRequired().Code), response.GetError().GetCode())
	assert.Nil(t, response.GetSession())
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestLivestreamLoginWorksWithoutTheCastersOfTheMainWorld(t *testing.T) {
	t.Setenv("VOCATIONS", "None,Sorcerer,Druid,Paladin,Knight")
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery("FROM players p INNER JOIN active_livestream_casters lc").WillReturnError(errors.New("table is missing"))
	mock.ExpectQuery("FROM `canary_w2`.players p INNER JOIN `canary_w2`.active_livestream_casters lc").
		WillReturnRows(sqlmock.NewRows(livestreamCasterColumns()).AddRow("Second Caster", 50, 1, 4, 128, 1, 2, 3, 4, 0, 1))

	response, err := (&GrpcServer{DB: db, Worlds: additionalWorldsFixture()[:1]}).Login(context.Background(), &login_proto_messages.LoginRequest{Email: "@livestream"})
	require.NoError(t, err)
	require.Nil(t, response.GetError())
	assert.Len(t, response.GetPlayData().GetCharacters(), 1)
	require.Len(t, response.GetPlayData().GetWorlds(), 1)
	assert.Equal(t, uint32(1), response.GetPlayData().GetWorlds()[0].GetId())
	assert.NoError(t, mock.ExpectationsWereMet())
}
