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

## Limit request headers

The controller applies these defaults to all HTTP and HTTPS Ingress requests, even after an upgrade with no configuration changes.

```yaml
maxHeaderBytes: 1Mi
maxHeaderValueSize: 16Ki
maxRequestHeaderValuesSize: 640Ki
```

`maxHeaderBytes` sets Go's parser limit on the HTTP and HTTPS listeners. Its maximum is 2147483647 bytes.
For HTTP/1, Go includes the request line and header names and allows extra space for buffering.
For HTTP/2, Go uses this setting to calculate the header list size.
If Go rejects a request during parsing, the controller cannot log or count it.

`maxHeaderValueSize` counts the bytes in all values for one header name.
`maxRequestHeaderValuesSize` counts the bytes in all header values for one request.
Both include the Host value. The controller counts parsed values before it changes any headers.
It excludes header names, separators, the request line, trailers and headers that it adds.

Use a positive whole number of bytes or a Kubernetes quantity such as `32Ki` or `1Mi`.
The per-header limit must be less than or equal to the request limit.
For Kubernetes, edit `manifest/config.yaml` and run `kubectl apply -k manifest/`.
For a standalone process, edit the file supplied with `-config` and restart the controller.
Ingress annotations cannot override these limits. The management listener uses separate settings.

The controller accepts values at the limit. If either value limit is exceeded, it returns HTTP 431 before routing the request.
After rollout, check access logs for 431 responses from clients with large cookies or authorization headers.
If you raise the value limits, allow room in `maxHeaderBytes` for header names and other request metadata.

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

## Request logs

The controller writes one structured `request` log entry when an ingress request finishes.
This includes redirects, authentication failures, missing routes, and upstream errors.
Management requests do not produce access logs.

The fields match the nginx ingress controller's default access-log fields:

| Fields | Meaning |
| --- | --- |
| `remote_addr`, `remote_user`, `time_local` | Client IP, supplied Basic authentication username, and completion time. |
| `request`, `status`, `body_bytes_sent` | Request line, final response status, and HTTP response body bytes written. |
| `http_referer`, `http_user_agent` | Referer and User-Agent request headers. |
| `request_length`, `request_time` | Estimated request size in bytes and handler duration in seconds. |
| `proxy_upstream_name`, `proxy_alternative_upstream_name` | Namespace-Service-port identifier and alternative upstream name. The alternative is empty because there is no canary routing. |
| `upstream_addr`, `upstream_status` | Connected upstream address and upstream HTTP response status. |
| `upstream_response_length`, `upstream_response_time` | Upstream HTTP body bytes read and elapsed time in seconds, including response reads. |
| `req_id`, `ja4` | Generated UUIDv7 request ID and TLS ClientHello fingerprint. |

The log also includes `host`, `path`, `backend`, `request_body_bytes`, and `request_complete`.
The request ID matches the `X-Request-Id` header forwarded upstream. Each request receives a new UUIDv7, including requests on reused connections.
JA4 comes from the TLS connection. Plain HTTP requests have an empty `ja4` field; client-supplied fingerprint headers are ignored.
When PROXY protocol is enabled, `remote_addr` uses the client address from that header.

`request_length_estimated` is always `true`: Go exposes parsed requests, not their original wire size.
The estimate uses an HTTP/1-style request line and header block, plus body bytes actually read.
It excludes framing and compression overhead. Logging does not buffer or drain request bodies.
Missing upstream measurements are null or empty. No upstream status is invented when a connection fails before a response arrives.

WebSocket upgrades log status 101 after the tunnel closes. Byte counts exclude upgraded tunnel traffic and handshake headers.
If response forwarding aborts, the log has `request_complete=false` and retains any response status already written.
If it aborts before a status is written, the log uses 499 for a canceled request or 500 otherwise.
These fallback values describe the failure; they do not imply that a response reached the client.

## Check a route

Use an Ingress with a concrete hostname, an HTTP path and a Service backend in the same namespace. For HTTPS, set the same hostname under `spec.tls[].hosts` and reference a Secret containing the corresponding PEM certificate and key in `tls.crt` and `tls.key`.

With a listener reachable at `127.0.0.1:8080`, replace the hostname and path below with values from the Ingress.

```sh
curl -i -H 'Host: app.example.test' http://127.0.0.1:8080/
```

A controller-generated 404 means no route matched the hostname and path. The plain text response is `upstream server not found`.

For controller errors 401, 404, 413, 502, 503 and 504, clients that explicitly accept `text/html` get a [Xess](https://design.within.website/) page unless they prefer plain text. The page includes its own fonts and styles. Use the request ID on the page to find the matching `req_id` in the access log. The controller forwards application error responses unchanged.

To preview the page, use an unmatched host.

```sh
curl -H 'Accept: text/html' -H 'Host: missing.invalid' http://127.0.0.1:8080/ -o error.html
```

If the logs show `proxying request`, inspect the logged backend URL, Service port and DNS reachability. For a TLS handshake failure, check the SNI hostname and look for `unknown secret` or `invalid TLS certificate` in the controller logs.

The ingress listeners start after the Ingress, Secret, and Service caches sync and the watcher publishes its first routing table. Verify an actual route when evaluating a rollout.
