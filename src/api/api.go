package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"
	"github.com/opentibiabr/login-server/src/api/limiter"
	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/database"
	"github.com/opentibiabr/login-server/src/logger"
	"github.com/opentibiabr/login-server/src/server"
	"google.golang.org/grpc"
)

type Api struct {
	Router         *gin.Engine
	DB             *sql.DB
	GrpcConnection *grpc.ClientConn
	server.ServerInterface
	BoostedCreatureID uint32
	BoostedBossID     uint32
	ServerPath        string
	CorePath          string
	LuaConfigManager  *configs.LuaConfigManager
	trustedProxies    trustedProxySet
	worlds            []configs.World
}

func Initialize(gConfigs configs.GlobalConfigs) *Api {
	var _api Api
	var err error

	_api.DB = database.PullConnection(gConfigs)
	_api.worlds = gConfigs.Worlds

	ipLimiter := &limiter.IPRateLimiter{
		Visitors: make(map[string]*limiter.Visitor),
		Mu:       &sync.RWMutex{},
	}
	ipLimiter.KeyForRequest = loginRateLimitKey(ipLimiter)

	ipLimiter.Init()

	gin.SetMode(gin.ReleaseMode)

	_api.Router = gin.New()
	_api.trustedProxies, err = parseTrustedProxySet(gConfigs.LoginServerConfigs.Http.TrustedProxies)
	if err != nil {
		logger.Error(fmt.Errorf("invalid %s configuration: %v", configs.EnvLoginTrustedProxiesKey, err))
		_api.trustedProxies = nil
	}
	_api.Router.Use(cors.Default())
	_api.Router.Use(logger.LogRequest())
	_api.Router.Use(gin.Recovery())
	_api.Router.Use(ipLimiter.Limit())
	_api.ServerPath = strings.TrimSpace(configs.GetEnvStr("SERVER_PATH", ""))
	if _api.ServerPath != "" {
		configPath := filepath.Join(_api.ServerPath, "config.lua")
		if _, statErr := os.Stat(configPath); statErr != nil {
			distPath := filepath.Join(_api.ServerPath, "config.lua.dist")
			if _, distErr := os.Stat(distPath); distErr == nil {
				configPath = distPath
			}
		}

		_api.LuaConfigManager, err = configs.NewLuaConfigManager(configPath)
		if err != nil {
			logger.Error(fmt.Errorf("error to load Lua configurations: %v", err))
		}
	}

	if _api.ServerPath != "" {
		_api.CorePath = filepath.ToSlash(_api.ServerPath)

		coreDirectory := strings.TrimSpace(_api.LuaConfigManager.GetString("coreDirectory"))
		if coreDirectory != "" {
			_api.CorePath = filepath.ToSlash(filepath.Join(_api.ServerPath, coreDirectory))
		}
	}

	_api.initializeRoutes()

	/* Generate HTTP/GRPC reverse proxy */

	_api.GrpcConnection, err = grpc.Dial(gConfigs.LoginServerConfigs.Grpc.Format(), grpc.WithInsecure())
	if err != nil {
		logger.Error(errors.New("couldn't start GRPC reverse proxy server, check if the login server is running and the GRPC port is open"))
	}

	return &_api
}

func (_api *Api) Run(gConfigs configs.GlobalConfigs) error {
	err := _api.httpServer(gConfigs.LoginServerConfigs.Http.Format()).ListenAndServe()

	/* Make sure we free the reverse proxy connection */
	if _api.GrpcConnection != nil {
		closeErr := _api.GrpcConnection.Close()
		if closeErr != nil {
			logger.Error(closeErr)
		}
	}

	return err
}

func (_api *Api) httpServer(address string) *http.Server {
	return &http.Server{
		Addr:              address,
		Handler:           _api.Router,
		ReadTimeout:       30 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
	}
}

func (_api *Api) GetName() string {
	return "api"
}

func (_api *Api) initializeRoutes() {
	_api.Router.POST("/", _api.login)
	_api.Router.POST("/login", _api.login)
	_api.Router.POST("/login.php", _api.login)
	_api.Router.POST("/crash-report", _api.crashReport)
}
