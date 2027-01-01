package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/friendlyventures/pepper-parcel/internal/service"
	"github.com/friendlyventures/pepper-parcel/internal/tracking"
	"github.com/friendlyventures/pepper-parcel/internal/worker"
)

func main() {
	state := flag.String("state", "state", "Private directory for this bot's state")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("configure Parcel with the setup helper, not command line secrets")
	}
	if err := run(*state); err != nil {
		log.Fatal(err)
	}
}

func run(dir string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	config, err := worker.FromEnv()
	if err != nil {
		return err
	}
	key, err := config.APIKey()
	if err != nil {
		return err
	}
	client, err := tracking.New(config.Mode, key)
	if err != nil {
		return fmt.Errorf("invalid tracking credentials for %s mode", config.Mode)
	}
	lock, err := config.Lock(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	handler, err := service.Open(dir, client, config.Mode)
	if err != nil {
		return err
	}
	return worker.Run(ctx, config, handler)
}
