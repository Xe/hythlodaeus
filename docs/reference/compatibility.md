---
title: ingress-nginx compatibility
navbar: Compatibility
description: Check routing and annotation support before migrating a workload.
---

# ingress-nginx compatibility

Hythlodaeus implements a subset of community ingress-nginx behavior. Before moving an Ingress, check both its annotations and its routing rules. A manifest can load successfully even when Hythlodaeus ignores a policy that controls access to its backend.

## Read the annotation inventory

The inventory covers 117 annotation names from the documentation table for ingress-nginx controller v1.15.1. It marks one as partial and 116 as unsupported. A missing key has no recorded assessment. Parser aliases, controller flags, ConfigMap keys, and Helm values fall outside this inventory. See `compatibility/annotations.json` in the repository.

The partial key is `nginx.ingress.kubernetes.io/backend-protocol`. The router lowercases its value and uses it as the backend URL scheme. If absent, it reads `kubernetes-simple-ingress-controller/backend-protocol`, then defaults to HTTP. HTTPS selects an HTTP/2 transport, so an HTTP/1.1-only TLS backend can fail. Other values, including GRPC and FCGI, have no corresponding protocol handler. The regression test verifies URL construction for a named Service port and the precedence of the two keys. See `server/route_test.go`.

## Check the workload

| Dependency | Current behavior |
| --- | --- |
| IngressClass or namespace labels | The watcher reads Ingresses across namespaces and ignores class and label selectors. A separate class alone cannot isolate a trial deployment. |
| Host and path rules | Host lookup uses exact keys. Each path is a Go regular expression, regardless of path type. The first match wins. For example, an Exact path of `/admin` can match `/admin-tools`. |
| Default backend | An Ingress containing only `spec.defaultBackend` produces no route. An unmatched request returns HTTP 404. |
| Upstream addresses | The router uses Service ports and DNS names under `svc.cluster.local`. It delegates endpoint selection to the Service. |
| TLS | The watcher loads certificates from Secrets in the Ingress namespace. Certificate selection starts with an exact SNI lookup. A wildcard Ingress host alone cannot select a certificate for its matching subdomains. |
| Access control and rewrites | Authentication, source IP allowlists, redirects, and rewrite annotations have no effect. Requests can reach a backend that relied on ingress-nginx to enforce access. |
| Helm and cluster integration | The repository supplies no replacement Helm chart, admission webhook, or Ingress status publisher. Chart labels and Service selectors require a separate deployment assessment. |
| Native NGINX extensions | The Go proxy has no NGINX configuration interpreter. Snippets, custom NGINX templates, and native modules require separate implementations or changes to the workload. |

## Assess a migration

Start with one workload in an isolated test cluster. Record the response status, redirect target, backend identity, and certificate for its expected hosts and paths on ingress-nginx. Repeat the requests against Hythlodaeus with the same manifests. Include requests that should be denied and paths that should miss. The repository's routing test covers a single constructed backend URL. Cluster admission, deployment upgrades, and traffic equivalence still need independent testing.
