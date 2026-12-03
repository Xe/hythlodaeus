package main

import (
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"

	"github.com/Xe/hythlodaeus/server"
	"github.com/Xe/hythlodaeus/watcher"
	"github.com/facebookgo/flagenv"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

var (
	configPath = flag.String("config", "", "path to controller configuration YAML")
	httpBind   = flag.String("http-bind", ":80", "the host:port to bind plain HTTP")
	httpsBind  = flag.String("https-bind", ":443", "the host:port to bind secure HTTPS")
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

	s := server.New(server.WithHTTPBind(*httpBind), server.WithHTTPSBind(*httpsBind))
	className := ""
	if !cfg.WatchAllIngressClasses {
		className = cfg.IngressClassName
	}
	w := watcher.New(client, s.Update, watcher.WithIngressClass(className))

	eg, ctx := errgroup.WithContext(context.Background())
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
