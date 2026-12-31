package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Xe/hythlodaeus/server"
	"github.com/Xe/hythlodaeus/watcher"
	"github.com/facebookgo/flagenv"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

var (
	managementBind = flag.String("management-bind", "127.0.0.1:9090", "the host:port for health checks and metrics")
	configPath     = flag.String("config", "", "path to controller configuration YAML")
	httpBind       = flag.String("http-bind", ":80", "the host:port to bind plain HTTP")
	httpsBind      = flag.String("https-bind", ":443", "the host:port to bind secure HTTPS")
)

func main() {
	flagenv.Parse()
	flag.Parse()

	cfg, err := loadConfig(*configPath)
	if err != nil {
		log.Fatalf("loading controller config: %v", err)
	}
	client, err := kubernetes.NewForConfig(getKubernetesConfig())
	if err != nil {
		log.Fatalf("can't make kubernetes client: %v", err)
	}

	s := server.New(
		server.WithHTTPBind(*httpBind),
		server.WithHTTPSBind(*httpsBind),
		server.WithManagementBind(*managementBind),
		server.WithProxyProtocol(cfg.UseProxyProtocol),
		server.WithMaxHeaderBytes(int(cfg.MaxHeaderBytes)),
		server.WithHeaderLimits(int64(cfg.MaxHeaderValueSize), int64(cfg.MaxRequestHeaderValuesSize)),
	)
	className := ""
	if !cfg.WatchAllIngressClasses {
		className = cfg.IngressClassName
	}
	w := watcher.New(client, s.Update, watcher.WithIngressClass(className))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	eg, ctx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		return s.Run(ctx)
	})
	eg.Go(func() error {
		return w.Run(ctx)
	})
	if err := eg.Wait(); err != nil {
		log.Fatal(err)
	}
}

func getKubernetesConfig() *rest.Config {
	config, err := rest.InClusterConfig()
	if err != nil {
		config, err = clientcmd.BuildConfigFromFlags("", filepath.Join(homeDir(), ".kube", "config"))
	}
	if err != nil {
		log.Fatalf("can't get kubernetes config: %v", err)
	}
	return config
}

func homeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	return os.Getenv("USERPROFILE") // windows
}
