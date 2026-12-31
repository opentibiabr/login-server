package main

import (
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/opentibiabr/login-server/src/api"
	"github.com/opentibiabr/login-server/src/configs"
	grpc_login_server "github.com/opentibiabr/login-server/src/grpc"
	"github.com/opentibiabr/login-server/src/logger"
	"github.com/opentibiabr/login-server/src/server"
)

var numberOfServers = 2
var initDelay = 200

func main() {
	var wg sync.WaitGroup
	wg.Add(numberOfServers)

	err := configs.Init()
	logger.Init(configs.GetLogLevel(), configs.GetLogFile())
	logger.Info("Welcome to OTBR Login Server")
	logger.Info("Configurations loaded")
	if err != nil {
		logger.Debug("Failed to load '.env' in dev environment, going with default.")
	}

	gConfigs := configs.GetGlobalConfigs()
	gConfigs.Worlds, err = configs.LoadWorlds(gConfigs.GameServerConfigs.Name, gConfigs.DBConfigs.Name)
	if err != nil {
		logger.Error(fmt.Errorf("invalid world list, not starting: %w", err))
		os.Exit(1)
	}
	for _, world := range gConfigs.Worlds {
		logger.Info(fmt.Sprintf("Additional world %d: %s %s:%d", world.ID, world.Name, world.IP, world.Port))
	}

	go startServer(&wg, gConfigs, grpc_login_server.Initialize(gConfigs))
	go startServer(&wg, gConfigs, api.Initialize(gConfigs))

	time.Sleep(time.Duration(initDelay) * time.Millisecond)
	gConfigs.Display()

	// wait until WaitGroup is done
	wg.Wait()
	logger.Info("Good bye...")
}

func startServer(
	wg *sync.WaitGroup,
	gConfigs configs.GlobalConfigs,
	server server.ServerInterface,
) {
	logger.Info(fmt.Sprintf("Starting %s server...", server.GetName()))
	logger.Error(server.Run(gConfigs))
	wg.Done()
	logger.Warn(fmt.Sprintf("Server %s is gone...", server.GetName()))
}
