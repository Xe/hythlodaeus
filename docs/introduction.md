---
title: What is Hythlodaeus?
navbar: Introduction
description: Learn how Hythlodaeus routes Kubernetes traffic and passes TLS fingerprints to Anubis.
---

# What is Hythlodaeus?

Hythlodaeus is a Kubernetes ingress controller written in Go. It aims to be a drop-in replacement for ingress-nginx. **It is currently very experimental.** It supports only a subset of ingress-nginx behavior today. [Check ingress-nginx compatibility](reference/compatibility.md)

An Ingress tells it which Service should receive requests for a given hostname and path. Hythlodaeus watches the Kubernetes API for changes, accepts HTTP and HTTPS connections, and forwards matching requests to the backend.

## Why use it with Anubis?

When an ingress controller terminates HTTPS, the original TLS handshake ends there. A backend such as Anubis sees the forwarded HTTP request and normally has no access to the client's handshake. Hythlodaeus uses that handshake to compute a JA4 fingerprint, a compact description of how the client negotiated TLS. It removes any client-supplied `X-Tls-Fingerprint-Ja4` header and sets the header from its own observation when a fingerprint is available.

This lets you put Anubis behind a Kubernetes Service and still give it a signal about the connecting client. The original TLS connection must reach Hythlodaeus for this to work. If a load balancer terminates TLS and opens a new TLS connection to the controller, the fingerprint describes the load balancer.

## Is it a fit for your cluster?

A good first use is an isolated cluster where you want to expose a Service over HTTPS and pass its traffic through Anubis. Hythlodaeus processes every class by default. You can restrict it to a single IngressClass. Most ingress-nginx annotations have no effect. If an existing application relies on the ingress for authentication or access restrictions, review those dependencies before sending traffic to it. [Check ingress-nginx compatibility](reference/compatibility.md)

To try the controller, follow the build instructions and verify a route to your Service. [Run Hythlodaeus](operations.md)
