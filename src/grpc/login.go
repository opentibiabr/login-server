package grpc_login_server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/opentibiabr/login-server/src/api/models"
	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/database"
	"github.com/opentibiabr/login-server/src/grpc/login_proto_messages"
	"github.com/opentibiabr/login-server/src/logger"
	"github.com/opentibiabr/login-server/src/serviceerrors"
	"github.com/sirupsen/logrus"
)

const DefaultLoginErrorCode = 3
const configurationErrorMessage = "Game world configuration error. Please contact support. Error: %s (LS-%d)."
const livestreamUnavailableMessage = "No active livestream casters found, or livestream login is disabled."

func (ls *GrpcServer) Login(ctx context.Context, in *login_proto_messages.LoginRequest) (*login_proto_messages.LoginResponse, error) {
	if database.IsLivestreamLogin(in.Email) {
		return ls.loginLivestream(ctx, in.Password)
	}

	acc, err := database.LoadAccount(ctx, in.Email, in.Password, ls.DB, ls.Passwords)
	if err != nil {
		return buildLoginErrorResponse(err, false), nil
	}

	if err := configs.ValidateGameServerName(configs.GetGameServerConfigs()); err != nil {
		logger.Error(err)
		configErr := toConfigurationError(err)
		return buildConfigurationErrorResponse(configErr, acc.IsAdmin()), nil
	}

	characters, err := database.LoadPlayers(ls.DB, acc)
	if err != nil {
		return buildLoginErrorResponse(err, acc.IsAdmin()), nil
	}

	additional := ls.loadAdditionalWorlds(ctx, acc)
	verification, err := acc.VerifyLoginSecondFactor(ctx, ls.DB, in.Token, in.TrustedDeviceToken, ls.AuthenticatorEncryptionKey, additional.worlds...)
	if err != nil {
		return buildLoginErrorResponse(err, acc.IsAdmin()), nil
	}
	spyTargets, err := database.LoadLivestreamSpyTargets(ctx, ls.DB, acc)
	if err != nil {
		spyTargets = nil
		if errors.Is(err, database.ErrLivestreamSpyTargetsUnavailable) {
			logger.Warn(fmt.Sprintf("Spy entries omitted for account %d: migrate account_livestream_spy_targets before enabling spy lists (%v)", acc.ID, err))
		} else {
			logger.Warn(fmt.Sprintf("Spy entries omitted for account %d: spy target lookup failed (%v)", acc.ID, err))
		}
	}
	characters = append(characters, spyTargets...)
	characters = append(characters, additional.characters...)
	if in.TrustDevice && verification.VerifiedWithAuthenticator {
		trustedToken, expiresAt, issueErr := acc.IssueTrustedDevice(ctx, ls.DB, in.DeviceName)
		if issueErr != nil {
			logger.Error(fmt.Errorf("trusted device issue failed: %w", issueErr))
		} else {
			verification.TrustedDeviceToken = trustedToken
			verification.TrustedDeviceExpiresAt = expiresAt
		}
	}

	var sessionKey string
	if verification.TrustedDeviceToken != "" && !verification.VerifiedWithAuthenticator {
		sessionKey, err = acc.CreateTrustedDeviceSession(ctx, ls.DB, verification.TrustedDeviceToken)
	} else {
		sessionKey, err = acc.CreateSession(ctx, ls.DB)
	}
	if err != nil {
		return buildLoginErrorResponse(err, acc.IsAdmin()), nil
	}

	res := login_proto_messages.LoginResponse{
		PlayData: &login_proto_messages.PlayData{
			Characters: characters,
			Worlds:     append(models.BuildWorldsMessage(configs.GetGameServerConfigs()), additional.messages...),
		},
		Session:                acc.GetGrpcSession(sessionKey, configs.GetLoginFreePremium()),
		TrustedDeviceToken:     verification.TrustedDeviceToken,
		TrustedDeviceExpiresAt: verification.TrustedDeviceExpiresAt,
	}

	logger.WithFields(logrus.Fields{
		"0": "gRPC",
		"1": "login",
	}).Debug("processed")

	return &res, nil
}

// additionalWorlds holds what a login lists from the worlds of WORLDS_FILE that could be read.
type additionalWorlds struct {
	worlds     []configs.World
	messages   []*login_proto_messages.World
	characters []*login_proto_messages.Character
}

// loadAdditionalWorlds leaves out a world whose schema cannot be read in time, so its maintenance does not stop the login
// to the other worlds.
func (ls *GrpcServer) loadAdditionalWorlds(ctx context.Context, acc *database.Account) additionalWorlds {
	var additional additionalWorlds
	for _, world := range ls.Worlds {
		characters, err := loadAdditionalWorld(ctx, ls.DB, acc, world)
		if err != nil {
			logger.Error(fmt.Errorf("world %q omitted from the login of account %d: %w", world.Name, acc.ID, err))
			continue
		}
		additional.worlds = append(additional.worlds, world)
		additional.messages = append(additional.messages, models.BuildAdditionalWorldMessage(world))
		additional.characters = append(additional.characters, characters...)
	}
	return additional
}

func loadAdditionalWorld(ctx context.Context, db *sql.DB, acc *database.Account, world configs.World) ([]*login_proto_messages.Character, error) {
	ctx, cancel := context.WithTimeout(ctx, database.WorldTimeout)
	defer cancel()

	characters, err := database.LoadWorldPlayers(ctx, db, acc, world)
	if err != nil {
		return nil, err
	}
	spyTargets, err := database.LoadWorldLivestreamSpyTargets(ctx, db, acc, world)
	if err != nil {
		logger.Warn(fmt.Sprintf("Spy entries of world %q omitted for account %d (%v)", world.Name, acc.ID, err))
		return characters, nil
	}
	return append(characters, spyTargets...), nil
}

func buildLoginErrorResponse(err error, includeAdminHint bool) *login_proto_messages.LoginResponse {
	publicErr, ok := serviceerrors.FromError(err)
	if !ok {
		publicErr = serviceerrors.LoginService(
			serviceerrors.CodeLoginServiceUnavailable,
			"LOGIN_SERVICE_UNAVAILABLE",
			err,
		)
	}

	if publicErr.Cause != nil {
		logger.Error(publicErr)
	}
	if includeAdminHint {
		publicErr = serviceerrors.WithHint(publicErr, serviceerrors.AdminHint(publicErr.Name))
	}

	return &login_proto_messages.LoginResponse{
		Error: &login_proto_messages.Error{
			Code:    uint32(publicErr.Code),
			Message: serviceerrors.MessageWithHint(publicErr),
		},
	}
}

func buildConfigurationErrorResponse(configErr *configs.ConfigurationError, includeAdminHint bool) *login_proto_messages.LoginResponse {
	publicErr := &serviceerrors.PublicError{
		Code:    configErr.Code,
		Name:    configErr.Name,
		Message: fmt.Sprintf(configurationErrorMessage, configErr.Name, configErr.Code),
	}
	if includeAdminHint {
		publicErr = serviceerrors.WithHint(publicErr, serviceerrors.AdminHint(configErr.Name))
	}

	return &login_proto_messages.LoginResponse{
		Error: &login_proto_messages.Error{
			Code:    uint32(configErr.Code),
			Message: serviceerrors.MessageWithHint(publicErr),
		},
	}
}

func toConfigurationError(err error) *configs.ConfigurationError {
	var configErr *configs.ConfigurationError
	if errors.As(err, &configErr) {
		return configErr
	}

	return &configs.ConfigurationError{
		Code:    configs.ConfigErrorCodeUnknown,
		Name:    configs.ConfigErrorUnknown,
		Message: err.Error(),
		Cause:   err,
	}
}

func (ls *GrpcServer) loginLivestream(ctx context.Context, password string) (*login_proto_messages.LoginResponse, error) {
	characters, err := database.LoadLivestreamCasters(ctx, ls.DB)
	if err != nil {
		logger.Error(err)
		// With several worlds, the main one is left out like any other that cannot be read.
		if len(ls.Worlds) == 0 {
			if errors.Is(err, database.ErrLivestreamCastersUnavailable) {
				return buildLivestreamUnavailableResponse(), nil
			}
			return nil, err
		}
	}

	var worlds []*login_proto_messages.World
	if err == nil {
		worlds = models.BuildWorldsMessage(configs.GetGameServerConfigs())
	}
	for _, world := range ls.Worlds {
		worldCtx, cancel := context.WithTimeout(ctx, database.WorldTimeout)
		casters, err := database.LoadWorldLivestreamCasters(worldCtx, ls.DB, world)
		cancel()
		if err != nil {
			logger.Error(fmt.Errorf("livestream casters of world %q omitted: %w", world.Name, err))
			continue
		}
		characters = append(characters, casters...)
		worlds = append(worlds, models.BuildAdditionalWorldMessage(world))
	}

	if len(characters) == 0 {
		return buildLivestreamUnavailableResponse(), nil
	}

	return &login_proto_messages.LoginResponse{
		PlayData: &login_proto_messages.PlayData{
			Characters: characters,
			Worlds:     worlds,
		},
		Session: buildLivestreamSession(password),
	}, nil
}

func buildLivestreamUnavailableResponse() *login_proto_messages.LoginResponse {
	return &login_proto_messages.LoginResponse{
		Error: &login_proto_messages.Error{
			Code:    DefaultLoginErrorCode,
			Message: livestreamUnavailableMessage,
		},
	}
}

func buildLivestreamSession(password string) *login_proto_messages.Session {
	sessionKey := database.LivestreamSessionAccount
	if password != "" {
		sessionKey += "\n" + password
	}

	return &login_proto_messages.Session{
		IsPremium:    false,
		PremiumUntil: 0,
		SessionKey:   sessionKey,
		LastLogin:    0,
	}
}
