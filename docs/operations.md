---
title: Run Hythlodaeus
navbar: Operations
description: Build and run the controller in an isolated Kubernetes cluster.
---

# Run Hythlodaeus

Hythlodaeus watches every namespace. By default it serves every Ingress, including those without a class. To run alongside another controller, select a dedicated class before deploying.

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

## Receive HAProxy PROXY protocol

To run behind `Xe/x/ingressd` or another proxy that sends PROXY headers, set this value in `manifest/config.yaml`:

```yaml
useProxyProtocol: true
```

For a standalone process, put the same value in the YAML file supplied with `-config=/path/to/config.yaml`.
Restart the process after editing. For Kubernetes, reapply `kubectl apply -k manifest/` to trigger a rollout.

The default is `false`. When enabled, both HTTP and HTTPS connections require a valid PROXY v1 or v2 header within five seconds.
For HTTPS, the proxy must send the header before the TLS handshake. `ingressd` sends PROXY v2 headers in this order.
The client address from the header becomes the request's remote address and is forwarded to backends through `X-Forwarded-For`.
The management listener continues to accept ordinary HTTP for health checks and metrics.

Restrict access to the public listeners to trusted proxies through firewall rules or Kubernetes network policies.
PROXY headers are not authenticated. Any peer that can connect can supply a client address.
Direct HTTP or HTTPS requests to these listeners fail when this setting is enabled.

## Select an Ingress class

The Kustomize base generates a ConfigMap from `manifest/config.yaml` and mounts its `config.yaml` key in the controller Pod. To serve only the class named `hythlodaeus`, set these values.

```yaml
watchAllIngressClasses: false
ingressClassName: hythlodaeus
```

Set `spec.ingressClassName` on each Ingress you want this instance to serve. If the field is absent, the controller checks the legacy `kubernetes.io/ingress.class` annotation. Restricted mode skips classless Ingresses. Class selection controls routing and certificate selection across all namespaces. The informers still list and watch cluster-wide.

Set `watchAllIngressClasses: true` to serve every class again. Reapply the Kustomize base after changing the file. Its generated ConfigMap name changes with the contents, triggering a Deployment rollout. For a standalone process, pass `-config=/path/to/config.yaml` and restart after editing.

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

## Health checks and metrics

The management listener starts before the Kubernetes caches sync. Standalone processes bind it to `127.0.0.1:9090` by default. Set `-management-bind` to change the address. The Deployment binds port 9090 on the Pod and publishes it through the `hythlodaeus-management` ClusterIP Service.

| Path | Response |
| --- | --- |
| `/healthz` | HTTP 200 while the management listener can serve requests. |
| `/readyz` | HTTP 503 during startup, then 200 once the watcher publishes its first routing table and both ingress ports are bound. |
| `/metrics` | Prometheus text metrics for ingress requests, routing updates, and the current route count. |

To inspect a replica locally, run `kubectl -n hythlodaeus port-forward deployment/hythlodaeus 9090:9090`, then run `curl http://localhost:9090/metrics`.

## Check a route

Use an Ingress with a concrete hostname, an HTTP path and a Service backend in the same namespace. For HTTPS, set the same hostname under `spec.tls[].hosts` and reference a Secret containing the corresponding PEM certificate and key in `tls.crt` and `tls.key`.

With a listener reachable at `127.0.0.1:8080`, replace the hostname and path below with values from the Ingress.

```sh
curl -i -H 'Host: app.example.test' http://127.0.0.1:8080/
```

A controller-generated 404 with the body `upstream server not found` means route lookup failed. If the logs show `proxying request`, inspect the logged backend URL, Service port and DNS reachability. For a TLS handshake failure, check the SNI hostname and look for `unknown secret` or `invalid TLS certificate` in the controller logs.

The ingress listeners start after the Ingress, Secret, and Service caches sync and the watcher publishes its first routing table. Verify an actual route when evaluating a rollout.
