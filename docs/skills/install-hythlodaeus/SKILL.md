---
name: install-hythlodaeus
description: Plan, install, and test the Hythlodaeus Kubernetes ingress controller. Identify the target platform and trace existing cluster traffic before choosing ingress, TLS, and Service settings.
---

# Install Hythlodaeus

Use the requested revision of [Xe/hythlodaeus](https://github.com/Xe/hythlodaeus).
Read `manifest/`, `docs/operations.md`, and `docs/reference/compatibility.md` from that revision.
Use the rendered manifests as the source of truth for deployment defaults.
For advice only, stop after the plan. Do not edit files or change the cluster.

## Identify the target

Match the requested cluster to `kubectl config get-contexts -o name`.
If the target is ambiguous, ask before you query a cluster.
Set `CTX` to the selected context in the shell.
Use that context explicitly for every command.

Start with read-only discovery. Use the permissions you have.
Do not print credentials, Secret contents, or full resource dumps.

```sh
k() { kubectl --context="$CTX" "$@"; }
k version
k get nodes -L eks.amazonaws.com/nodegroup,cloud.google.com/gke-nodepool,kubernetes.azure.com/agentpool,kubernetes.io/arch
k get nodes -o 'custom-columns=NODE:.metadata.name,PROVIDER:.spec.providerID,OS:.status.nodeInfo.osImage'
k api-resources --verbs=list -o name
k get deployments,daemonsets -A
k get ingressclass
k get ingress -A
k get services -A -o wide
```

Compare the server version, node labels, provider ID scheme, and platform controllers.
For example, an AWS instance ID identifies infrastructure. An EKS node group label adds evidence for EKS.
Look for distribution markers such as a K3s version suffix or OpenShift cluster operators.
Keep the distribution, cloud provider, and load balancer implementation separate.

If access fails, record which facts remain unknown.
Use available namespace views, infrastructure code, or redacted output from the operator.
Treat forbidden queries as unknowns. Ask only for missing facts that affect the plan.

## Trace a working route

Find a healthy application with the intended audience, such as public clients or tailnet clients.
If the cluster serves both, compare one route of each type.
Follow each route from its hostname to the backend.

1. Inspect the Ingress class, host, path, TLS reference, backend, and relevant annotations.
   Match the class to its controller and the Service selector to controller Pods.
   If the cluster uses Gateway API, inspect GatewayClass, Gateway listeners, and route parent references.
   Hythlodaeus reads Ingress resources. Plan a separate Ingress for a Gateway route.
2. Inspect the controller Service ports, loadBalancerClass, address, externalTrafficPolicy, and provider annotations.
   Compare its status with DNS and the intended network.
   Look for an external TCP proxy, node port mappings, or host ports.
   Trace TLS termination and PROXY headers through each hop.
3. Inspect the backend Service port and its EndpointSlices.
   Review relevant NetworkPolicies and namespace admission labels.
   Make sure that controller Pods can reach the API, DNS, and backends at `<service>.<namespace>.svc.cluster.local`.
4. Look for cert-manager, ExternalDNS, and Helm, Flux, or Argo CD ownership on the selected resources.
   Inspect only relevant fields, such as issuer names and DNS targets.
   Locate the source manifests before proposing edits. An installed controller alone does not prove ownership.

Report the likely platform, evidence, traffic path, and unresolved decisions.
Name the resources that support each recommendation. Omit sensitive identifiers.
If no route exists, use the available controllers and the requested exposure to propose a test path.

## Choose the installation

Run `kubectl kustomize manifest/` from the repository root.
Plan a separate copy or overlay in the target deployment repository.
Preserve the generated ConfigMap reference. Prefer a published image digest or commit tag over `devel`.

- **Shared cluster.** Set `watchAllIngressClasses: false` and choose an unused `ingressClassName`.
  Set the same `spec.ingressClassName` on the test Ingress.
  The example Ingress lacks a class. Leave other controllers and the default class intact.
  Use a concrete hostname, an HTTP path, and a Service in the Ingress namespace.
  For HTTPS, match the hostname under `spec.tls[].hosts` to a certificate in that namespace.
  Review unsupported authentication and access rules before any migration.
- **Managed or local load balancer.** For a proven TCP load balancer, use `type: LoadBalancer` on the traffic Service.
  Match the intended visibility and provider configuration. Do not copy allocated addresses or resource IDs.
  For MetalLB, inspect available pools and advertisements. For K3s ServiceLB, inspect port conflicts with Traefik.
- **Tailscale.** The repository base uses ClusterIP with `tailscale.com/expose`.
  Remove that annotation from every deployment that does not need tailnet exposure.
- **Private or local access.**
  For an external proxy, make sure that it can reach the selected address.
  Without a load balancer, use a port-forward for a local test or an established node mapping.
- **Listeners.** Keep management port 9090 internal. Forward TCP ports 80 and 443.
  Preserve the original TLS handshake for JA4.
  The base sets `useProxyProtocol: true`. Set it to `false` for ordinary TCP or direct port-forward tests.
  Enable it only for trusted, restricted senders that supply PROXY v1 or v2 on both ports before HTTP or TLS.
  Tailscale exposure alone does not establish this.

Explain that the ClusterRole grants cluster-wide access to Secret contents even with a dedicated class.
Identify existing Hythlodaeus resources and ownership conflicts before installation.
Include the expected exposure, DNS effects, and rollback steps in the plan.
If the user has not authorized those changes, ask before applying them.

## Deploy and test

Use the established GitOps workflow for managed resources.
For direct installation, set `DIR` to the prepared Kustomize directory.
Review the rendered resources and the diff before applying changes.
For a new namespace, review the local render first.
After authorization, apply only the rendered Namespace before the first server diff.
Exit code 1 from `kubectl diff` means differences. Stop on errors.

```sh
kubectl kustomize "$DIR"
k diff -k "$DIR"
```

```sh
k apply -k "$DIR"
k -n hythlodaeus rollout status deployment/hythlodaeus --timeout=180s
k -n hythlodaeus get service hythlodaeus
```

Use the actual namespace for customized installations.
Check `/readyz` on management port 9090 through a Pod port-forward.
Test an authorized hostname and path through the intended entry point before any DNS cutover.
For an IP address, use `curl --resolve "$HOST:443:$IP" "https://$HOST$ROUTE"` to preserve SNI and certificate checks.
For PROXY protocol, send the request through the configured proxy.
Check the expected backend response and the controller access log.

If a check fails, stop the cutover. Inspect Service events, Pod logs, and backend endpoints.
Revert only the authorized changes through the same deployment workflow.
Report rollout, route, and TLS results separately. Mark untested paths explicitly.
