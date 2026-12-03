package main

import (
	"embed"
	"log"
	"os"
	"os/signal"
	"syscall"
)

//go:embed web/*
var webAssets embed.FS

func main() {
	log.SetFlags(log.LstdFlags)
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "/data"
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Printf("warning: cannot create data dir %s: %v", dataDir, err)
	}

	cfg := LoadConfig(dataDir)
	if _, err := os.Stat(cfg.ConfigPath); os.IsNotExist(err) {
		_ = cfg.Save()
	}

	ros := NewROS(cfg)
	st := NewStore(cfg)
	mon := NewMonitor(cfg, ros, st)
	ai := NewAI(cfg, st)
	wm := NewWANManager(cfg, ros, st)
	mon.SetWANManager(wm)
	mon.SetAI(ai)

	go mon.Run()

	srv := NewServer(cfg, st, mon, ai, wm, ros, webAssets)

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		log.Printf("shutting down, saving state...")
		_ = st.SaveIfDue(true)
		_ = cfg.Save()
		os.Exit(0)
	}()

	if err := srv.Start(); err != nil {
		log.Fatal(err)
	}
}
