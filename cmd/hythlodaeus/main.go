package main

import (
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"

	"git.xeserv.us/Techaro/hythlodaeus/server"
	"git.xeserv.us/Techaro/hythlodaeus/watcher"
	"github.com/facebookgo/flagenv"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

var (
	httpBind  = flag.String("http-bind", ":80", "the host:port to bind plain HTTP")
	httpsBind = flag.String("https-bind", ":443", "the host:port to bind secure HTTPS")
)

func main() {
	flagenv.Parse()
	flag.Parse()

	client, err := kubernetes.NewForConfig(getKubernetesConfig())
	if err != nil {
		log.Fatalf("can't make kubernetes client: %v", err)
	}

	s := server.New(server.WithHTTPBind(*httpBind), server.WithHTTPSBind(*httpsBind))
	w := watcher.New(client, func(payload *watcher.Payload) {
		s.Update(payload)
	})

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
