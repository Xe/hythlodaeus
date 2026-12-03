---
title: Run Hythlodaeus
navbar: Operations
description: Build and run the controller in an isolated Kubernetes cluster.
---

# Run Hythlodaeus

Use an isolated Kubernetes test cluster. Hythlodaeus watches every namespace and processes Ingresses regardless of their class. A separate IngressClass does not isolate a trial from existing routes.

## Build and configure the controller

From the repository root, use Go 1.27.3 or later.

```sh
go test ./...
go build -o hythlodaeus ./cmd/hythlodaeus
./hythlodaeus -help
```

The HTTP listener defaults to `:80` and the HTTPS listener to `:443`. To use unprivileged loopback ports for a local test, run the following command.

```sh
./hythlodaeus -http-bind 127.0.0.1:8080 -https-bind 127.0.0.1:8443
```

The controller first tries in-cluster credentials. Outside a Pod it falls back to `$HOME/.kube/config` (or `$USERPROFILE/.kube/config` when `HOME` is empty). The process also needs DNS resolution and network access to backend Services at `<service>.<namespace>.svc.cluster.local`. API access alone is insufficient to proxy traffic from a laptop.

## Run inside Kubernetes

The Kustomize base in `manifest/` deploys the controller in the `hythlodaeus` namespace. It uses the bake target's default image, `ghcr.io/xe/hythlodaeus:devel`. Passing builds of `main` publish the `devel` tag and a full commit SHA tag for Linux amd64 and arm64. To pin a revision, set the image in `manifest/kustomization.yaml` to a build your cluster can pull.

From the repository root, run:

```sh
kubectl apply -k manifest/
kubectl -n hythlodaeus rollout status deployment/hythlodaeus
kubectl -n hythlodaeus get service hythlodaeus --watch
```

The Service requests a load balancer for TCP ports 80 and 443. Once your cluster's load balancer provider assigns an external address, point the Ingress hostname at it. Use TCP forwarding on port 443 so Hythlodaeus receives the original client TLS handshake.

The controller ServiceAccount can list and watch Services, Secrets, and Ingresses cluster-wide. This grants read access to Secret contents across namespaces.

## Check a route

Use an Ingress with a concrete hostname, an HTTP path and a Service backend in the same namespace. For HTTPS, set the same hostname under `spec.tls[].hosts` and reference a Secret containing the corresponding PEM certificate and key in `tls.crt` and `tls.key`.

With a listener reachable at `127.0.0.1:8080`, replace the hostname and path below with values from the Ingress.

```sh
curl -i -H 'Host: app.example.test' http://127.0.0.1:8080/
```

A controller-generated 404 with the body `upstream server not found` means route lookup failed. If the logs show `proxying request`, inspect the logged backend URL, Service port and DNS reachability. For a TLS handshake failure, check the SNI hostname and look for `unknown secret` or `invalid TLS certificate` in the controller logs.

The listeners start after the first watcher update. The controller does not wait for all informer caches to sync before publishing routes. It has no dedicated health endpoint, Ingress status publisher or graceful connection drain. Verify an actual route when evaluating a rollout.
