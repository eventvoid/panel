package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"modularnost/internal/agent"
	"modularnost/internal/docker"
	"modularnost/internal/firewall"
	"modularnost/internal/healthcheck"
	"modularnost/internal/modules"
	"modularnost/internal/nodecred"
	"modularnost/internal/stackfile"
	"modularnost/internal/store"
	"modularnost/internal/updates"
	"modularnost/internal/web"
)

// version is set at build time with -ldflags "-X main.version=..."; "dev" otherwise.
var version = "dev"

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// bootstrapAdmin creates the first admin when there are no users: the password
// is PANEL_ADMIN_PASSWORD, or generated and logged once.
func bootstrapAdmin(db *store.DB) error {
	n, err := db.CountUsers()
	if err != nil || n > 0 {
		return err
	}
	password := os.Getenv("PANEL_ADMIN_PASSWORD")
	generated := password == ""
	if generated {
		password = store.NewToken()[:16]
	}
	u, err := db.CreateUser(env("PANEL_ADMIN_USER", "admin"), password, store.RoleAdmin)
	if err != nil {
		return err
	}
	if generated {
		log.Printf("created user %q with password: %s (change it after logging in)", u.Username, password)
	} else {
		log.Printf("created user %q", u.Username)
	}
	return nil
}

// syncStackFile makes the stack file say what runs now. An update from the
// panel moves the service, not the file: a later install.sh or stack deploy
// would put the old image back. Doing it on start also covers a rollback.
func syncStackFile(dk *docker.Client, path string) {
	self, err := dk.Self(context.Background())
	if err != nil || self.Image == "" {
		log.Printf("stack file: cannot tell which image runs: %v", err)
		return
	}
	changed, err := stackfile.Retag(path, self.Image)
	switch {
	case err != nil:
		log.Printf("stack file %s: %v", path, err)
	case changed:
		log.Printf("stack file %s now uses %s", path, self.Image)
	}
}

// firewallMode runs the node firewall: the same binary, one per node, with the
// host's network and NET_ADMIN and no Docker socket (ADR 9). It listens on
// nothing; it asks the panel what to allow.
func firewallMode(ctx context.Context, mode string) {
	if mode == "firewall-clear" {
		if err := firewall.Clear(ctx); err != nil {
			log.Fatalf("firewall: %v", err)
		}
		log.Print("firewall: the chain is gone")
		return
	}
	token, core := firewallToken(), os.Getenv("PANEL_CORE_URL")
	if token == "" || core == "" {
		log.Fatal("PANEL_CORE_URL and either PANEL_FIREWALL_TOKEN or PANEL_MODULE_SECRET are required in firewall mode")
	}
	node := os.Getenv("PANEL_NODE")
	if node == "" {
		node, _ = os.Hostname()
	}
	log.Printf("modularnost %s: firewall for node %q, rules from %s", version, node, core)
	firewall.Run(ctx, core, token, node, 30*time.Second)
}

func firewallToken() string {
	if token := os.Getenv("PANEL_FIREWALL_TOKEN"); token != "" {
		return token
	}
	if secret := os.Getenv("PANEL_MODULE_SECRET"); secret != "" {
		return firewall.Token(secret)
	}
	return ""
}

func writeNodeCredentials(in io.Reader, out io.Writer) error {
	raw, err := io.ReadAll(in)
	if err != nil {
		return fmt.Errorf("read module secret: %w", err)
	}
	secret := strings.TrimRight(string(raw), "\n")
	if secret == "" {
		return errors.New("node-credentials requires a module secret on stdin")
	}
	publicKey := nodecred.AgentSigningKey(secret).Public().(ed25519.PublicKey)
	_, err = fmt.Fprintf(out, "PANEL_AGENT_PUBLIC_KEY=%s\nPANEL_AGENT_PROBE_KEY=%x\nPANEL_FIREWALL_TOKEN=%s\n",
		base64.RawStdEncoding.EncodeToString(publicKey), nodecred.AgentProbeKey(secret), nodecred.FirewallToken(secret))
	if err != nil {
		return fmt.Errorf("write node credentials: %w", err)
	}
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		if err := healthcheck.Check(os.Getenv("PANEL_MODE"), env("PANEL_ADDR", ":8080")); err != nil {
			log.Fatal(err)
		}
		return
	}
	mode := os.Getenv("PANEL_MODE")
	if mode == "node-credentials" {
		if err := writeNodeCredentials(os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if mode == "firewall" || mode == "firewall-clear" {
		firewallMode(ctx, mode)
		return
	}

	dk, err := docker.New()
	if err != nil {
		log.Fatalf("docker: %v", err)
	}
	defer dk.Close()

	// Agent mode: the same binary, one per node, only reads container stats.
	if mode == "agent" {
		creds, err := agent.NewCredentials(os.Getenv("PANEL_MODULE_SECRET"), os.Getenv("PANEL_AGENT_PUBLIC_KEY"), os.Getenv("PANEL_AGENT_PROBE_KEY"))
		if err != nil {
			log.Fatal(err)
		}
		node := os.Getenv("PANEL_NODE")
		if node == "" {
			if node, err = dk.NodeName(ctx); err != nil {
				log.Fatalf("node name: %v", err)
			}
		}
		addr := env("PANEL_ADDR", ":8080")
		log.Printf("modularnost %s: agent for node %q listening on %s", version, node, addr)
		if err := listenHTTP(ctx, addr, agent.Routes(creds, node, dk)); err != nil {
			log.Fatal(err)
		}
		return
	}

	db, err := store.Open(env("PANEL_DB", "modularnost.db"))
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer db.Close()

	if err := db.PurgeExpiredTokens(ctx); err != nil {
		log.Printf("purging expired tokens: %v", err)
	}
	go db.RunTokenCleanup(ctx, 6*time.Hour)
	if err := bootstrapAdmin(db); err != nil {
		log.Fatalf("first admin: %v", err)
	}

	// Random per start by default: modules get the new token on the next discovery.
	secret := env("PANEL_MODULE_SECRET", store.NewToken())

	web.Version = version
	registry := modules.NewRegistry(dk, secret, db)
	// Gives modules their token without waiting for someone to open a page.
	go registry.Refresh(ctx)

	checker := updates.New(version, os.Getenv("PANEL_UPDATE_CHECK") != "off")
	go checker.Run(ctx, 6*time.Hour)
	catalog := modules.NewCatalog(ctx, db)
	go catalog.Run(ctx)

	if path := os.Getenv("PANEL_STACK_FILE"); path != "" {
		go syncStackFile(dk, path)
	}

	proxies, err := web.ParseProxies(os.Getenv("PANEL_TRUSTED_PROXIES"))
	if err != nil {
		log.Fatalf("PANEL_TRUSTED_PROXIES: %v", err)
	}

	// What the installer saw on this host: the SSH ports to keep and the
	// listeners that were there before it ran.
	var fw web.FirewallConfig
	if fw.SSH, err = firewall.ParseInts(os.Getenv("PANEL_FIREWALL_SSH")); err != nil {
		log.Fatalf("PANEL_FIREWALL_SSH: %v", err)
	}
	if fw.Keep, err = firewall.ParsePorts(os.Getenv("PANEL_FIREWALL_KEEP")); err != nil {
		log.Fatalf("PANEL_FIREWALL_KEEP: %v", err)
	}

	if err := fw.Seed(db); err != nil {
		log.Fatalf("firewall: %v", err)
	}

	addr := env("PANEL_ADDR", ":8080")
	srv := &web.Server{
		Addr:         addr,
		Secret:       secret,
		Firewall:     fw,
		Docker:       dk,
		DB:           db,
		Modules:      registry,
		Catalog:      catalog,
		Updates:      checker,
		AgentService: os.Getenv("PANEL_AGENT_SERVICE"),
		StackFile:    os.Getenv("PANEL_STACK_FILE"),
		Shutdown:     ctx,
		Install: web.InstallSettings{
			Mode:   os.Getenv("PANEL_INSTALL_MODE"),
			Port:   os.Getenv("PANEL_PORT"),
			Config: os.Getenv("PANEL_CONFIG"),
		},

		TrustedProxies: proxies,
		Metrics:        agent.NewCollector(os.Getenv("PANEL_AGENT_SERVICE"), env("PANEL_AGENT_PORT", "8080"), secret, dk),
	}
	if path := os.Getenv("PANEL_REGISTRY_KEY_FILE"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			log.Fatalf("registry key: %v", err)
		}
		key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil {
			log.Fatal("registry key must be 32 bytes in hex")
		}
		srv.RegistryEncryption, err = store.RegistryCipher(key)
		if err != nil {
			log.Fatalf("registry key: %v", err)
		}
	}
	if service := strings.TrimSpace(os.Getenv("PANEL_TRUSTED_PROXY_SERVICE")); service != "" {
		go srv.RunTrustedProxyRefresh(ctx, service)
	}
	go srv.RunUpdateBackupCleanup(ctx)
	log.Printf("modularnost %s listening on %s", version, addr)
	if err := listenHTTP(ctx, addr, srv.Routes()); err != nil {
		log.Fatal(err)
	}
}
