---
title: ingress-nginx compatibility
navbar: Compatibility
description: Check routing and annotation support before migrating a workload.
---

# ingress-nginx compatibility

Hythlodaeus implements a subset of community ingress-nginx behavior. Before moving an Ingress, check both its annotations and its routing rules. A manifest can load successfully even when Hythlodaeus ignores a policy that controls access to its backend.

## Read the annotation inventory

The inventory covers 117 annotation names from the documentation table for ingress-nginx controller v1.15.1. See `compatibility/annotations.json` for the full list. The following settings cover the workloads surveyed in Alrest. Annotation names in the table use the prefix `nginx.ingress.kubernetes.io/`.

| Annotation | Behavior |
| --- | --- |
| `backend-protocol` | HTTP is the default. HTTPS negotiates TLS with the upstream. GRPC uses cleartext HTTP/2 and forwards gRPC trailers. The legacy `kubernetes-simple-ingress-controller/backend-protocol` key is a fallback. |
| `auth-type`, `auth-secret`, `auth-realm` | Basic Auth reads an htpasswd file from the `auth` key of a Secret in the Ingress namespace. Use bcrypt, APR1, SHA or SSHA hashes. Missing or invalid credentials receive 401 with a realm challenge. An unavailable auth configuration receives 503. |
| `ssl-redirect` | Plain HTTP requests receive a 308 redirect to HTTPS when the route's Ingress declares TLS for that host. Explicit `true` enables the redirect on every route of that Ingress. Explicit `false` disables it. Redirects precede authentication. |
| `proxy-body-size` | Limits streamed request bodies in bytes or with a binary K, M or G suffix. Zero or omission leaves uploads unlimited. A known oversized request receives 413 before proxying. With chunked uploads, the upstream can receive a partial body before the limit is reached. |
| `proxy-read-timeout`, `proxy-send-timeout` | Positive whole seconds set deadlines for individual upstream socket reads and writes, including upgraded WebSocket connections. |
| `proxy-buffer-size` | Controls the upstream response header limit. Response bodies stream through Go's reverse proxy. The NGINX body-buffer count and busy-buffer settings have no effect. |

WebSocket clients can request a standard HTTP/1.1 Upgrade directly. Hythlodaeus handles the handshake and tunnels the connection without an NGINX configuration snippet.

## Check the workload

| Dependency | Current behavior |
| --- | --- |
| IngressClass or namespace labels | All namespaces and classes are included by default. Set `watchAllIngressClasses: false` and `ingressClassName` in the controller configuration to select a class. Namespace label filters are unsupported. |
| Host and path rules | An exact host takes priority over a single-label wildcard host. Exact paths match literally. Prefix paths match whole path elements. ImplementationSpecific paths use literal string prefixes. The longest matching path wins, then Exact. Older Ingresses win remaining conflicts, followed by namespace and name. |
| Default backend | An Ingress containing only `spec.defaultBackend` produces no route. An unmatched request returns HTTP 404. |
| Upstream addresses | The router uses Service ports and DNS names under `svc.cluster.local`. It delegates endpoint selection to the Service. |
| TLS | The watcher loads certificates from Secrets in the Ingress namespace. Certificate selection checks exact and single-label wildcard hosts. Secret changes refresh the routing table. |
| Access control and rewrites | Basic Auth and HTTPS redirects are available as described above. External auth, source IP allowlists and rewrite annotations remain unsupported. |
| Helm and cluster integration | The repository supplies no replacement Helm chart, admission webhook, or Ingress status publisher. Chart labels and Service selectors require a separate deployment assessment. |
| Native NGINX extensions | The Go proxy has no NGINX configuration interpreter. Snippets, custom NGINX templates, and native modules require separate implementations or changes to the workload. |

## Assess a migration

Start with one workload in an isolated test cluster. Record the response status, redirect target, backend identity, and certificate for its expected hosts and paths on ingress-nginx. Repeat the requests against Hythlodaeus with the same manifests. Include requests that should be denied and paths that should miss. Check gRPC trailers, WebSocket upgrades and upload limits for workloads that use them.
