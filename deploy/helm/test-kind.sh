#!/usr/bin/env bash
# Installs the chart into the current kube context (a kind cluster) with a fake
# issuer, then checks readiness, /login, upgrade and rollback.
# Requires an image tagged twisty:ci already loaded into the cluster.
set -euo pipefail
cd "$(dirname "$0")"

kubectl create secret generic twisty-secrets \
  --from-literal=oidc-client-secret=fake \
  --from-literal=AWS_ACCESS_KEY_ID=fake \
  --from-literal=AWS_SECRET_ACCESS_KEY=fake \
  --from-literal=oidc-cookie-key="$(head -c 32 /dev/urandom | base64)" \
  --from-literal=oidc-account-key="$(head -c 32 /dev/urandom | base64)" \
  --from-literal=invites.toml=$'epoch = 1\n[[invite]]\nemail = "a@example.com"\n'
kubectl apply -f ci/stub.yaml
kubectl rollout status deploy/stub --timeout=120s

helm install t twisty -f ci/values.yaml --wait --timeout 180s
kubectl port-forward svc/t 18080:8080 >/dev/null &
PF=$!
trap 'kill $PF' EXIT
for _ in $(seq 30); do
  curl -sf -o /dev/null localhost:18080/login && break
  sleep 1
done
test "$(curl -s -o /dev/null -w '%{http_code}' localhost:18080/login)" = 200
test "$(curl -s -H 'Accept: text/html' -o /dev/null -w '%{http_code} %{redirect_url}' localhost:18080/app)" = "302 http://localhost:18080/login"
test "$(curl -s -o /dev/null -w '%{http_code}' localhost:18080/)" = 200

helm upgrade t twisty -f ci/values.yaml --set resources.requests.cpu=10m --wait --timeout 180s
helm rollback t 1 --wait --timeout 180s
test "$(helm history t -o json | grep -o '"revision"' | wc -l | tr -d ' ')" = 3

# invitesToml renders a ConfigMap, mounts it and points --invites at it.
helm upgrade t twisty -f ci/values.yaml --set-string invitesToml=$'epoch = 1\n[[invite]]\nemail = "b@example.com"\n' --wait --timeout 180s
kubectl get configmap t-invites -o jsonpath='{.data.invites\.toml}' | grep -q b@example.com
kubectl get deploy t -o jsonpath='{.spec.template.spec.containers[0].args}' | grep -q -- --invites=/etc/twisty-invites/invites.toml

# Fail closed: a missing publicUrl or secret name is rejected at install.
! helm install bad twisty -f ci/values.yaml --set publicUrl= --dry-run
! helm install bad twisty -f ci/values.yaml --set existingSecret= --dry-run
echo OK
