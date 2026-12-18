package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/enrich"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/server"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdproxy"
)

var version = "0.1.0"

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if cmd == "serve" || cmd == "wsd-proxy" {
		// Daemon output goes to the journal as JSON; the std log package
		// routes through it too. WS_LOG_LEVEL=debug shows UI poll requests.
		level := slog.LevelInfo
		if strings.EqualFold(os.Getenv("WS_LOG_LEVEL"), "debug") {
			level = slog.LevelDebug
		}
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	} else {
		log.SetFlags(0)
		log.SetPrefix("workshop-spawner: ")
	}
	switch cmd {
	case "serve":
		if err := runServe(); err != nil {
			log.Fatal(err)
		}
	case "list":
		if err := runList(); err != nil {
			log.Fatal(err)
		}
	case "probe":
		if err := runProbe(); err != nil {
			log.Fatal(err)
		}
	case "wsd-proxy":
		if len(os.Args) != 4 {
			log.Fatal("usage: workshop-spawner wsd-proxy <listen-socket> <target-socket>")
		}
		if err := wsdproxy.Run(os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
	case "validate":
		if err := runValidate(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "version":
		fmt.Println("workshop-spawner " + version)
	default:
		fmt.Fprintf(os.Stderr, "usage: workshop-spawner [serve|list|probe|validate|version]\n")
		os.Exit(1)
	}
}

func runValidate(args []string) error {
	for _, arg := range args {
		key, value, ok := strings.Cut(arg, "=")
		if !ok {
			return fmt.Errorf("usage: workshop-spawner validate key=value ...")
		}
		if err := config.ValidateValue(key, value); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	return nil
}

func build(cfg config.Config) (*wsd.Client, *inventory.Aggregator, *oc.Manager, func()) {
	cleanup := func() {}
	socketPath := cfg.WorkshopSocket
	if os.Getuid() == 0 && cfg.UID != 0 {
		proxyPath, stop, err := wsdproxy.Start(context.Background(), cfg.UID, cfg.GID, cfg.Groups, cfg.WorkshopSocket)
		if err != nil {
			log.Printf("WARNING: cannot start user-context workshopd proxy: %v", err)
		} else {
			socketPath = proxyPath
			cleanup = stop
			log.Printf("workshopd connections run as uid %d (%s) via proxy", cfg.UID, cfg.User)
		}
	}
	client := wsd.New(socketPath)
	var git *enrich.Git
	if cfg.GitEnabled {
		git = enrich.NewGit(30*time.Second, cfg.UID, cfg.GID)
	}
	var lxd *enrich.LXD
	if cfg.LXDEnabled {
		lxd = enrich.NewLXD(cfg.LXDSocket, cfg.LXDProject)
	}
	store := oc.NewStore(cfg.OpencodeConfigDir, cfg.UID, cfg.GID)
	ocm := oc.NewManager(client, store, oc.NewNpm(cfg.NPMRegistry, time.Hour))
	agg := inventory.New(client, git, lxd, ocm, cfg.GitEnabled, cfg.LXDEnabled)
	return client, agg, ocm, cleanup
}

func runServe() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	client, agg, ocm, cleanup := build(cfg)
	defer cleanup()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go agg.Run(ctx, cfg.RefreshInterval)
	var lxd *enrich.LXD
	if cfg.LXDEnabled {
		lxd = enrich.NewLXD(cfg.LXDSocket, cfg.LXDProject)
	}
	srv, err := server.New(cfg, client, agg, ocm, lxd)
	if err != nil {
		return err
	}
	return srv.ListenAndServe(ctx)
}

func runList() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	_, agg, _, cleanup := build(cfg)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	agg.Refresh(ctx)
	snap := agg.Snapshot()
	if snap.DaemonError != "" {
		return fmt.Errorf("workshopd: %s", snap.DaemonError)
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATUS\tPROJECT\tBASE\tSDKS\tOPENCODE\tLAST USED")
	for _, e := range snap.Entries {
		sdks := ""
		for i, s := range e.SDKs {
			if i > 0 {
				sdks += ","
			}
			sdks += s.Name
		}
		ocv := "-"
		if e.OC != nil && e.OC.Installed != "" {
			ocv = e.OC.Installed
			if e.OC.Latest != "" && !e.OC.UpToDate {
				ocv += " (latest " + e.OC.Latest + ")"
			}
		}
		last := "-"
		if e.Stats != nil && !e.Stats.LastUsedAt.IsZero() {
			last = e.Stats.LastUsedAt.Format("2006-01-02 15:04")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.Name, e.Status, e.ProjectPath, e.Base, sdks, ocv, last)
	}
	w.Flush()
	for _, o := range snap.Orphans {
		fmt.Printf("ORPHAN: %s (%s)\n", o.Instance, o.Status)
	}
	return nil
}

func runProbe() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	fmt.Printf("config: port=%d user=%s uid=%d\n", cfg.Port, cfg.User, cfg.UID)
	fmt.Printf("workshop socket: %s\n", cfg.WorkshopSocket)
	if _, err := os.Stat(cfg.WorkshopSocket); err != nil {
		fmt.Printf("  NOT ACCESSIBLE: %v\n", err)
	} else {
		fmt.Println("  exists")
	}
	fmt.Printf("lxd socket: %s (project: %q)\n", cfg.LXDSocket, cfg.LXDProject)
	if _, err := os.Stat(cfg.LXDSocket); err != nil {
		fmt.Printf("  NOT ACCESSIBLE: %v\n", err)
	} else {
		fmt.Println("  exists")
	}
	fmt.Printf("opencode config dir: %s\n", cfg.OpencodeConfigDir)

	client, _, _, cleanup := build(cfg)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	info, err := client.SysInfo(ctx)
	if err != nil {
		return fmt.Errorf("workshopd probe failed: %w", err)
	}
	fmt.Printf("workshopd version: %s (boot %s)\n", info.Version, info.BootID)
	projects, err := client.Projects(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("projects: %d\n", len(projects))
	for _, p := range projects {
		fmt.Printf("  %s -> %s\n", p.ID, p.Path)
		ws, err := client.Workshops(ctx, p.ID)
		if err != nil {
			fmt.Printf("    workshops error: %v\n", err)
			continue
		}
		for _, wi := range ws.Workshops {
			fmt.Printf("    [%s] %s base=%s runtime=%s sdks=%d\n", wi.Status, wi.Name, wi.Base, wi.Runtime, len(wi.Sdks))
			for _, s := range wi.Sdks {
				for _, m := range s.Mounts {
					fmt.Printf("      mount %s/%s:%s host=%q target=%q\n", wi.Name, s.Name, m.Plug.Name, m.HostSource, m.WorkshopTarget)
				}
			}
		}
		for _, f := range ws.Files {
			fmt.Printf("    [file] %s -> %s\n", f.Name, f.Path)
		}
	}
	if cfg.LXDEnabled {
		lxd := enrich.NewLXD(cfg.LXDSocket, cfg.LXDProject)
		instances, err := lxd.Instances(ctx)
		if err != nil {
			fmt.Printf("lxd probe failed: %v\n", err)
		} else {
			fmt.Printf("lxd instances: %d\n", len(instances))
			for _, inst := range instances {
				fmt.Printf("  %s status=%s created=%s last-used=%s\n", inst.Name, inst.Status,
					inst.CreatedAt.Format(time.RFC3339), inst.LastUsedAt.Format(time.RFC3339))
				for k, v := range inst.Config {
					if len(k) > 4 && k[:5] == "user." {
						fmt.Printf("    %s=%s\n", k, v)
					}
				}
			}
		}
	}
	return nil
}
