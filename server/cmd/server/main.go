// Command server runs the Go rewrite of the finances-tracker backend.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sudo-kraken/finances-tracker/server/internal/api"
	"github.com/sudo-kraken/finances-tracker/server/internal/config"
	"github.com/sudo-kraken/finances-tracker/server/internal/db"
	"github.com/sudo-kraken/finances-tracker/server/internal/oidc"
)

func main() {
	logger := log.New(os.Stdout, "", log.LstdFlags)
	if err := run(logger); err != nil {
		logger.Fatal(err)
	}
}

func run(logger *log.Logger) error {
	cfg := config.Load()

	if !cfg.SecretKeyValid() {
		return errors.New("SECRET_KEY must be set to a long, random value.")
	}

	// Validate the optional OIDC configuration exactly like init_oidc:
	// RuntimeError-level failures abort startup.
	coreValues := map[string]string{
		"OIDC_ISSUER_URL":    cfg.OIDCIssuerURL,
		"OIDC_CLIENT_ID":     cfg.OIDCClientID,
		"OIDC_CLIENT_SECRET": cfg.OIDCClientSecret,
		"OIDC_REDIRECT_URI":  cfg.OIDCRedirectURI,
	}
	client, err := oidc.New(coreValues, cfg.OIDCAutoProvision, cfg.OIDCOnly, cfg.OIDCDisplayName)
	if err != nil {
		return err
	}

	database, dialect, err := db.Connect(cfg.DatabaseFolder, cfg.DatabaseURI)
	if err != nil {
		return fmt.Errorf("database connect: %w", err)
	}
	defer database.Close()

	// Migrations run at startup under the dialect-appropriate lock.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := db.UpgradeSchema(ctx, database, dialect); err != nil {
		return fmt.Errorf("schema migration: %w", err)
	}
	logger.Printf("database ready (%s)", dialect)

	server := api.New(cfg, database, dialect, client, logger)
	httpServer := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)
	errCh := make(chan error, 1)

	go func() {
		logger.Printf("listening on %s", cfg.ListenAddr())
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case sig := <-shutdown:
		logger.Printf("received %v; shutting down", sig)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(ctx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
	}
	return nil
}
