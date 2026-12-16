#!/usr/bin/env bash
# Starts (or reuses) a kind cluster with Harbor installed from its Helm chart
# and writes the connection settings to build/harbor/<cluster>.env.
#
#   test/harbor/up.sh            # prints the env file path
#   HARBOR_CLUSTER=harbor-op-6 test/harbor/up.sh
#
# Harbor is exposed on a NodePort that kind maps to a free host port, and
# externalURL matches it so the registry token service works for pushes.
#
# The cluster also runs a plain registry (namespace upstream) that proxy-cache
# tests use as their upstream. Harbor reaches it inside the cluster at
# UPSTREAM_URL; tests push to it from the host at UPSTREAM_REGISTRY.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

cluster="${HARBOR_CLUSTER:-harbor-op-int}"
node_image="mirror.gcr.io/kindest/node:v1.35.8@sha256:07b2536e30b803ed61d1677a79df6115f798ce64c80f9e22f6ed45afd09323c0"
# HARBOR_VERSION picks a Harbor minor from test/harbor/versions.yaml (default:
# the first entry).
versions=scripts/ci/harbor-versions.py
harbor_minor="$($versions get "${HARBOR_VERSION:-}" minor)"
chart="$($versions get "$harbor_minor" chart)"
chart_repo="$($versions get "$harbor_minor" repo)"
chart_version="$($versions get "$harbor_minor" chartVersion)"
extra_values="$($versions get "$harbor_minor" values)"
node_port=30002
upstream_node_port=30005
upstream_image="ghcr.io/distribution/distribution:3.1.4@sha256:94008c394651b45f139c049c66cb4cdeb419b58bbc209af22d89165896a3813f"
# Harbor's own nginx (values.yaml) serves the fake scanner's metadata.
scanner_image="mirror.gcr.io/goharbor/nginx-photon:v2.15.5@sha256:b713892116929b074ee6bef656ac9246218f01b5ac88fd08f5468e7d4e83fe79"
admin_password="Harbor12345"
env_file="build/harbor/${cluster}.env"
mkdir -p build/harbor

log() { echo "harbor-up: $*" >&2; }

free_port() {
	python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'
}

# kind picks host ports before Docker binds them, so another process can take
# one in between. Only that error is retried, with new ports.
create_cluster() {
	local port upstream_port out
	port="${HARBOR_HOST_PORT:-$(free_port)}"
	upstream_port="$(free_port)"
	log "creating kind cluster $cluster (host port $port)"
	local config
	config="$(mktemp)"
	cat >"$config" <<YAML
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: ${node_port}
        hostPort: ${port}
        listenAddress: 127.0.0.1
        protocol: TCP
      - containerPort: ${upstream_node_port}
        hostPort: ${upstream_port}
        listenAddress: 127.0.0.1
        protocol: TCP
YAML
	local status=0
	if command -v ci-kind-config >/dev/null; then
		# Tekton CI: the node pulls through the CI cluster's registrygate and
		# keeps its image cache between builds, keyed by the cluster's name.
		out="$(ci-kind-config --name "$cluster" --image "$node_image" "$config" | kind create cluster --wait 120s --config=- 2>&1)" || status=$?
	else
		out="$(kind create cluster --name "$cluster" --image "$node_image" --wait 120s --config "$config" 2>&1)" || status=$?
	fi
	rm -f "$config"
	if ((status == 0)); then
		echo "$out" >&2
		return 0
	fi
	echo "$out" >&2
	kind delete cluster --name "$cluster" >&2 || true
	if grep -q 'port is already allocated' <<<"$out"; then
		return 75
	fi
	return 1
}

if ! kind get clusters 2>/dev/null | grep -qx "$cluster"; then
	for attempt in 1 2 3; do
		rc=0
		create_cluster || rc=$?
		if [[ $rc -eq 0 ]]; then break; fi
		if [[ $rc -ne 75 || $attempt -eq 3 ]]; then
			log "creating kind cluster failed"
			exit 1
		fi
		log "host port already allocated; retrying (attempt $((attempt + 1)) of 3)"
	done
fi

kubectl_ctx="kind-${cluster}"
port="$(docker port "${cluster}-control-plane" "${node_port}/tcp" | head -1 | sed 's/.*://')"
url="http://127.0.0.1:${port}"

log "installing Harbor ${harbor_minor} (chart ${chart_version})"
helm_args=(--version "$chart_version" -f test/harbor/values.yaml)
if [[ -n "$chart_repo" ]]; then helm_args+=(--repo "$chart_repo"); fi
if [[ -n "$extra_values" ]]; then helm_args+=(-f "$extra_values"); fi
helm upgrade --install harbor "$chart" "${helm_args[@]}" \
	--kube-context "$kubectl_ctx" --namespace harbor --create-namespace \
	--set "externalURL=${url}" \
	--wait --timeout 10m >&2

log "waiting for ${url}"
for _ in $(seq 1 120); do
	if curl -fsS -o /dev/null "${url}/api/v2.0/ping"; then
		break
	fi
	sleep 2
done
curl -fsS -o /dev/null "${url}/api/v2.0/ping"

log "starting the upstream registry"
kubectl --context "$kubectl_ctx" apply -f - >&2 <<YAML
apiVersion: v1
kind: Namespace
metadata:
  name: upstream
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: upstream
  namespace: upstream
spec:
  replicas: 1
  selector:
    matchLabels: {app: upstream}
  template:
    metadata:
      labels: {app: upstream}
    spec:
      containers:
        - name: registry
          image: ${upstream_image}
          ports:
            - containerPort: 5000
          readinessProbe:
            httpGet: {path: /v2/, port: 5000}
---
apiVersion: v1
kind: Service
metadata:
  name: upstream
  namespace: upstream
spec:
  type: NodePort
  selector: {app: upstream}
  ports:
    - port: 5000
      targetPort: 5000
      nodePort: ${upstream_node_port}
YAML
kubectl --context "$kubectl_ctx" -n upstream rollout status deployment/upstream --timeout 5m >&2

# Harbor answers 412 on its scan-all API until it has a default scanner. The
# fake scanner only answers the metadata request Harbor checks when the
# scanner is registered; nothing is ever scanned with it.
log "starting the fake scanner"
kubectl --context "$kubectl_ctx" apply -f - >&2 <<'YAML'
apiVersion: v1
kind: ConfigMap
metadata:
  name: fake-scanner
  namespace: upstream
data:
  nginx.conf: |
    worker_processes 1;
    pid /tmp/nginx.pid;
    error_log /dev/stderr;
    events {
      worker_connections 64;
    }
    http {
      access_log off;
      client_body_temp_path /tmp/client_body;
      proxy_temp_path /tmp/proxy;
      fastcgi_temp_path /tmp/fastcgi;
      uwsgi_temp_path /tmp/uwsgi;
      scgi_temp_path /tmp/scgi;
      server {
        listen 8080;
        location = /api/v1/metadata {
          default_type "application/vnd.scanner.adapter.metadata+json; version=1.0";
          return 200 '{"scanner": {"name": "fake", "vendor": "harbor-operator tests", "version": "1.0"}, "capabilities": [{"consumes_mime_types": ["application/vnd.oci.image.manifest.v1+json", "application/vnd.docker.distribution.manifest.v2+json"], "produces_mime_types": ["application/vnd.scanner.adapter.vuln.report.harbor+json; version=1.0"]}], "properties": {}}';
        }
      }
    }
YAML
kubectl --context "$kubectl_ctx" apply -f - >&2 <<YAML
apiVersion: apps/v1
kind: Deployment
metadata:
  name: fake-scanner
  namespace: upstream
spec:
  replicas: 1
  selector:
    matchLabels: {app: fake-scanner}
  template:
    metadata:
      labels: {app: fake-scanner}
    spec:
      containers:
        - name: nginx
          image: ${scanner_image}
          command: ["nginx", "-g", "daemon off;", "-c", "/etc/fake-scanner/nginx.conf"]
          ports:
            - containerPort: 8080
          readinessProbe:
            httpGet: {path: /api/v1/metadata, port: 8080}
          volumeMounts:
            - name: config
              mountPath: /etc/fake-scanner
      volumes:
        - name: config
          configMap:
            name: fake-scanner
---
apiVersion: v1
kind: Service
metadata:
  name: fake-scanner
  namespace: upstream
spec:
  selector: {app: fake-scanner}
  ports:
    - port: 8080
      targetPort: 8080
YAML
kubectl --context "$kubectl_ctx" -n upstream rollout status deployment/fake-scanner --timeout 5m >&2

# Harbor makes its first scanner the default.
scanners="$(curl -fsS -u "admin:${admin_password}" "${url}/api/v2.0/scanners")"
if [[ "$scanners" != *'"uuid"'* ]]; then
	log "registering the fake scanner"
	# Harbor answers 500 when its ping of the new Service fails, which can
	# happen for a few seconds after the rollout.
	for _ in $(seq 1 30); do
		status="$(curl -sS -o build/harbor/scanner-register.out -w '%{http_code}' -u "admin:${admin_password}" -H 'Content-Type: application/json' \
			-d '{"name": "fake-scanner", "url": "http://fake-scanner.upstream.svc.cluster.local:8080", "description": "answers Harbor metadata requests only"}' \
			"${url}/api/v2.0/scanners")" || status=000
		if [[ "$status" == 201 ]]; then break; fi
		sleep 2
	done
	if [[ "$status" != 201 ]]; then
		log "registering the fake scanner failed with HTTP ${status}: $(cat build/harbor/scanner-register.out)"
		kubectl --context "$kubectl_ctx" -n harbor logs deployment/harbor-core --tail 40 >&2 || true
		exit 1
	fi
fi

# A cluster made by an older version of this script has no host port for the upstream.
upstream_host="$(docker port "${cluster}-control-plane" "${upstream_node_port}/tcp" 2>/dev/null | head -1 | sed 's/.*://' || true)"

cat >"$env_file" <<ENV
HARBOR_URL=${url}
HARBOR_ADMIN_USER=admin
HARBOR_ADMIN_PASSWORD=${admin_password}
HARBOR_CLUSTER=${cluster}
HARBOR_MINOR=${harbor_minor}
UPSTREAM_URL=http://upstream.upstream.svc.cluster.local:5000
UPSTREAM_REGISTRY=${upstream_host:+127.0.0.1:${upstream_host}}
ENV
log "ready: ${env_file}"
echo "$env_file"
