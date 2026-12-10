# Hosted Twisty: Google sign-in setup and operations

A human follows this. Do each step in order and do not move on until its **Check** passes.
Placeholders are written `<like-this>`. Never paste a real secret into this repo, a ticket, a chat or a log.

Settings below come from the Helm chart (`deploy/helm/twisty`) and the code in `internal/hostedauth`, `internal/routebuild/hosted.go` and `internal/cli/build.go`.

## Values you choose first

| Placeholder | Meaning | Example |
|---|---|---|
| `<host>` | Public DNS name | `twisty.example.com` |
| `<public-url>` | `https://<host>`. Scheme and host only, no path, no trailing slash. | `https://twisty.example.com` |
| `<ns>` | Kubernetes namespace | `twisty` |
| `<release>` | Helm release name | `twisty` |
| `<secret>` | Name of the Kubernetes Secret | `twisty-secrets` |

You need: `kubectl` and `helm` pointed at the target cluster, `openssl`, and a Google account that will own the Google Cloud project.

## 1. Google Cloud project

1. Open <https://console.cloud.google.com/projectcreate>.
2. Project name `twisty-hosted` (any name). Leave organization as is. Click **Create**.
3. Select the new project in the project picker at the top.

**Check:** the project name shows in the top bar.

## 2. OAuth consent screen

Console path: **Google Auth Platform** (search for it in the top bar). On older consoles: **APIs & Services > OAuth consent screen**.

1. If it says "Google Auth Platform not configured yet", click **Get started**.
2. **Branding / App information:** app name `Twisty`, user support email your own address.
3. **Audience:** choose **External**.
4. **Contact information:** your email. Accept the policy and click **Create**.
5. **Data Access** (older consoles: "Scopes") > **Add or remove scopes**. Select only:
   - `openid`
   - `.../auth/userinfo.email`

   Do not add `profile` or any other scope. Save.

**Check:** Data Access lists exactly those two scopes, both marked non-sensitive.

### Testing vs Production

New apps start in **Testing**. In Testing only addresses listed under **Audience > Test users** can sign in, so the invite list would be doubly gated and every invitee must be added twice. Move to Production:

1. **Audience > Publishing status > Publish app > Confirm.**
2. Read what the console says next.

**Check, and record the answer in the PR or ticket:** with only the non-sensitive `openid` and `email` scopes Google is expected to let the app go to **In production** with no review. If the console instead shows "Needs verification" or asks for a verification submission, stop and report it. That answers the open question in YOBR-47. Until it is resolved, stay in Testing and add each invitee under **Test users** (limit 100).

## 3. OAuth client

Console path: **Google Auth Platform > Clients > Create client** (older: **APIs & Services > Credentials > Create credentials > OAuth client ID**).

1. Application type **Web application**. Name `twisty-hosted`.
2. **Authorized redirect URIs > Add URI:** `<public-url>/auth/callback`, exactly, e.g. `https://twisty.example.com/auth/callback`. Leave Authorized JavaScript origins empty.
3. **Create.** Copy the **Client ID** (ends in `.apps.googleusercontent.com`) and the **Client secret**.

The Client ID is not secret and goes into Helm values. The Client secret goes only into the Kubernetes Secret (step 4). If you download the JSON, delete the file after step 4.

**Check:** the redirect URI matches `publicUrl` character for character (https, no trailing slash). Twisty builds the redirect from `--public-url`, never from the request `Host` header, so a mismatch shows as Google's `redirect_uri_mismatch` error at sign-in.

## 4. Secret

The chart reads one existing Secret (`existingSecret`) mounted at `/etc/twisty`. It must have these three keys:

| Secret key | Becomes | Setting the chart passes |
|---|---|---|
| `oidc-client-secret` | `/etc/twisty/oidc-client-secret` | `TWISTY_OIDC_CLIENT_SECRET_FILE` |
| `oidc-cookie-key` | `/etc/twisty/oidc-cookie-key` | `TWISTY_OIDC_COOKIE_KEY_FILE` |
| `oidc-account-key` | `/etc/twisty/oidc-account-key` | `TWISTY_OIDC_ACCOUNT_KEY_FILE` |

The invite allowlist is not in the Secret. It lives in the chart value `invitesToml` (step 4a), which the chart renders into a ConfigMap mounted at `/etc/twisty-invites` and passes as `--invites=/etc/twisty-invites/invites.toml`.

Twisty refuses these three secrets on the command line. It reads each from the environment (`TWISTY_OIDC_CLIENT_SECRET`, `TWISTY_OIDC_COOKIE_KEY`, `TWISTY_OIDC_ACCOUNT_KEY`) or from the file named by the same variable plus `_FILE`. Setting both for one secret is an error. The chart uses the `_FILE` form.

**Cookie key** (`oidc-cookie-key`): base64 of 32 random bytes.
**Account-id key** (`oidc-account-key`): base64 of 32 random bytes, `openssl rand -base64 32`. Keep it separate from the cookie key and never reuse one for the other. Hosted mode will not start without it.

- Rotating the account key changes every user's `account_id`. Sessions are unaffected, so users stay signed in, but any data keyed by the old id becomes unreachable. Rotate only on suspected compromise.
- Rotating the cookie key signs everyone out but does not change account ids.
- One-time change at deploy: account ids are now derived from this key rather than the cookie key, so existing ids change once.

### 4a. Write the invite list

Put the allowlist in your Helm values as `invitesToml` (step 6). Emails are not secret, but they are personal data, so keep the values file in a private repo.

```toml
epoch = 1

[[invite]]
email = "<your-google-email>"
role = "operator"

[[invite]]
email = "<friend@example.com>"
# expires = 2027-01-31      # optional, valid through that day (UTC)
# role = "user"             # default
```

Rules the server enforces: at least one entry or Twisty will not start; `email` must be a bare address (no display name); no duplicate emails; `role` is `user` or `operator`; unknown keys are rejected. Make yourself `operator`: only operators can call `/api/refresh-viewport`, which clears the shared tile cache.

`helm lint` and the chart's CI check `invitesToml` with the app's own loader, so an invalid list fails at render time rather than at pod start.

### 4b. Create the Secret

The two generated keys are never written to disk. Paste the client secret when prompted (`-s` hides it).

```sh
read -rs GOOGLE_CLIENT_SECRET; echo
kubectl create namespace <ns>
kubectl -n <ns> create secret generic <secret> \
  --from-literal=oidc-client-secret="$GOOGLE_CLIENT_SECRET" \
  --from-literal=oidc-cookie-key="$(openssl rand -base64 32)" \
  --from-literal=oidc-account-key="$(openssl rand -base64 32)"
unset GOOGLE_CLIENT_SECRET
```

Skip `create namespace` if it exists. If your cluster uses a secret manager (External Secrets, Sealed Secrets), produce a Secret with the same three keys instead.

**Check:**

```sh
kubectl -n <ns> get secret <secret> -o json | jq '.data | keys'
```

prints exactly `["oidc-account-key","oidc-client-secret","oidc-cookie-key"]`. Do not print the values.

## 5. DNS and TLS

1. Create a DNS record for `<host>` pointing at your ingress controller's address (`kubectl get svc -A | grep -i ingress` for the external IP or name). An `A` or `CNAME` as appropriate.
2. Arrange a TLS certificate for `<host>`. Google requires `https` for the redirect URI. How depends on the cluster; with cert-manager, add its `cert-manager.io/cluster-issuer` annotation under `ingress.annotations` below and a `tls` entry whose `secretName` it fills.
3. The map update stream `/api/segments/stream` is a long-lived SSE connection. Your ingress must not buffer it or cut it off early. For ingress-nginx add annotations `nginx.ingress.kubernetes.io/proxy-buffering: "off"` and `nginx.ingress.kubernetes.io/proxy-read-timeout: "3600"`.

**Check:** `dig +short <host>` returns your ingress address.

## 6. Install

Clone the repo and work from its root; every command in this step runs there:

```sh
git clone https://github.com/yardbirdsax/twisty.git
cd twisty
```

Save the following as `values-hosted.yaml` in that root (no secrets in it; the client ID is public, and the invite list is not secret). `<client-id>` is the full Client ID copied in step 3, suffix included, e.g. `123456-abc.apps.googleusercontent.com`. Do not add the suffix again.

```yaml
publicUrl: <public-url>
existingSecret: <secret>
oidc:
  clientId: <client-id>
  # leave issuer unset: the default is Google
invitesToml: |
  epoch = 1

  [[invite]]
  email = "<your-google-email>"
  role = "operator"
ingress:
  enabled: true
  className: <ingress-class>
  host: <host>
  tls:
    - secretName: <tls-secret>
      hosts: [<host>]
  annotations: {}   # step 5 annotations
persistence:
  enabled: true
```

Install (chart path `deploy/helm/twisty` is relative to the repo root):

```sh
helm upgrade --install <release> deploy/helm/twisty -n <ns> -f values-hosted.yaml --wait --timeout 30m
```

The first start downloads and imports the Pennsylvania extract into the bundled Valhalla and Overpass (roughly 25 minutes, 8 Gi memory requests); see `deploy/helm/README.md`. Twisty stays not ready until both answer.

**Check:**

```sh
kubectl -n <ns> get pods
kubectl -n <ns> logs deploy/<release> | head
```

The twisty pod is `1/1 Running` and the log contains `Hosted mode: public listener on :8080`. If it exits, the message names the missing flag (`hosted mode requires --oidc-account-key, ...`) or the bad invites file.

## 7. Sign-in check (real Google)

Signed out:

```sh
curl -s -o /dev/null -w '%{http_code} %{redirect_url}\n' -H 'Accept: text/html' <public-url>/app
curl -s -o /dev/null -w '%{http_code}\n' <public-url>/api/session
curl -s -o /dev/null -w '%{http_code}\n' <public-url>/login
```

**Check:** `302 <public-url>/login`, then `401`, then `200`. Nothing else is reachable signed out.

Signed in, in a browser:

1. Open `<public-url>/app`. You land on the sign-in page. Click the Google button.
2. Pick the Google account whose address is in `invitesToml`. Approve. You return to the editor.
3. In DevTools > Application > Cookies, `__Host-twisty_session` exists (HttpOnly, Secure).
4. Use the logout control. You return to `/login`; the cookie is gone.
5. Sign in again with a Google account that is **not** in `invitesToml`. You land on `/login?error=1`, and `kubectl -n <ns> logs deploy/<release> | grep "login rejected"` shows the rejection.

**Check:** steps 2, 4 and 5 behave as stated. Step 5 proves the allowlist is enforced. Step 2 satisfies "real-Google login works end to end".

## Operations

To change the allowlist, edit `invitesToml` in your values file and deploy it (for a GitOps cluster, a one-line PR that adds an `[[invite]]` entry). The chart updates the invites ConfigMap. No pod restart is needed: kubelet syncs ConfigMap mounts on its own schedule (about a minute), then Twisty polls the file every 5 s.

Upgrade with the edited values file:

```sh
helm upgrade <release> deploy/helm/twisty -n <ns> -f values-hosted.yaml --wait --timeout 30m
```

Confirm the reload:

```sh
kubectl -n <ns> logs deploy/<release> | grep "invites:"
```

A good reload logs `invites: reloaded entries=<n> epoch=<e>`. A bad file logs `invites: reload failed; keeping last good list`: the old list stays in force, so fix `invitesToml` and deploy again.

### Invite someone

Add a `[[invite]]` block with their Google account email to `invitesToml`, deploy, confirm the reload. Their first sign-in works with no restart. Emails are matched case-insensitively and the Google account email must be verified.

### Revoke one person

Delete their `[[invite]]` block (or set `expires` to a past date) from `invitesToml`, deploy, confirm the reload. The next request from them is rejected, and any open map stream closes within the re-check interval. **Check:** their browser returns to `/login`.

### Revoke everyone

Increase `epoch` in `invitesToml` (e.g. `1` to `2`), deploy, confirm the reload log shows the new epoch. Every existing session is rejected and everyone signs in again.

### Rotate keys

Keys are read at startup, so restart after changing them.

| Key | When | Effect |
|---|---|---|
| `oidc-cookie-key` | suspected cookie compromise, or routine | Everyone is signed out. Account ids do not change. |
| `oidc-account-key` | suspected compromise only | Every `account_id` changes. Users stay signed in; data keyed by the old id is unreachable. |
| `oidc-client-secret` | Google secret leaked | Create a new secret in the Google client (**Google Auth Platform > Clients > twisty-hosted > Add secret**), update the Secret, restart, then disable the old one in Google. No sign-out. |

Rotate one key (example is the cookie key):

```sh
kubectl -n <ns> patch secret <secret> --type merge \
  -p "{\"stringData\":{\"oidc-cookie-key\":\"$(openssl rand -base64 32)\"}}"
kubectl -n <ns> rollout restart deploy/<release>
kubectl -n <ns> rollout status deploy/<release>
```

**Check:** the new pod logs `Hosted mode: public listener`, and a browser that was signed in is sent to `/login` (cookie key) or stays signed in (account key, client secret).

## If something fails

| Symptom | Likely cause |
|---|---|
| Google shows `redirect_uri_mismatch` | Redirect URI in step 3 differs from `publicUrl` + `/auth/callback`. |
| Google shows "access blocked" or "app not verified" | App still in Testing and the user is not under Test users, or Production needs verification (step 2). |
| Lands on `/login?error=1` for an invited user | Not in `invitesToml`, expired, or email not verified. Check `login rejected` in the logs. |
| Pod exits at start | Missing key in the Secret, empty or invalid `invitesToml`, or both `X` and `X_FILE` set. The log names the cause. |
| Map stream drops or never updates | Ingress buffering or timeout (step 5.3). |

## Upgrade and roll back

Upgrade to a newer chart or image with the same values file:

```sh
helm upgrade <release> deploy/helm/twisty -n <ns> -f values-hosted.yaml --wait --timeout 30m
```

Roll back:

```sh
helm history <release> -n <ns>
helm rollback <release> <revision> -n <ns> --wait
```

The Valhalla and Overpass volumes survive both, so there is no re-import. Secrets are not part of the release and are not rolled back. `helm uninstall` also leaves the volumes; delete them only to drop the map data (see `deploy/helm/README.md`).

**Check:** run the smoke test below after every upgrade or rollback.

Key rotation, inviting, revoking one person and revoking everyone (bump `epoch`) are in **Operations** above. Do not rotate `oidc-account-key` casually: it orphans every user's browser-local drafts.

## Ingress access logs

The OAuth `code` arrives in the query string of `/auth/callback`. Configure the ingress, proxy or tunnel access log to drop the query on that path, or log the path only. Twisty's own logs never contain query strings or request text. The smoke test greps for a leaked `code=`.

## Smoke test

`deploy/helm/smoke-test.sh` checks the signed-out surface from outside the cluster and exits non-zero on any failed check:

- `/` and `/docs` are `200` (public), `/app` redirects to `/login`, and `/login` is `200`.
- Every `/api/*` route answers `401` signed out, for GET and POST.
- `/healthz`, `/readyz` and `/debug/pprof/` are not served on the public listener.

```sh
deploy/helm/smoke-test.sh <public-url>
```

To also grep the pod logs, first do the manual checklist below with a test address, a test coordinate and a test invite email, then run:

```sh
NAMESPACE=<ns> RELEASE=<release> \
TEST_ADDRESS='<address you searched>' TEST_COORD='<lat,lon you placed>' TEST_EMAIL='<email you invited>' \
deploy/helm/smoke-test.sh <public-url>
```

The logs must contain none of those values and no `code=` parameter. The script runs `kubectl logs` for the last hour, so run it soon after the checklist.

### Manual checklist (real accounts)

The script cannot sign in. Do these in a browser against `<public-url>` and tick each:

- [ ] Sign in with an invited account (step 7).
- [ ] Sign in with a non-invited account: you land on `/login?error=1`.
- [ ] Place waypoints in Pennsylvania. Routes and scores appear.
- [ ] Leave the page idle for 2 or more minutes. The map update stream is still alive through the ingress (place another waypoint; scores still update).
- [ ] Search an address. Results appear.
- [ ] Export GPX and KML. Both download.
- [ ] Revoke the account (see **Revoke one person**) while the stream is open. The tab returns to `/login` within the re-check interval.
- [ ] Log out. You return to `/login`.
- [ ] Sign in as two accounts in one browser (separate profiles or sessions). Each sees only its own drafts.
- [ ] Run the script with log checks, as above.

## Deployment on k3s behind Cloudflare Tunnel

The private [`yardbirdsax/home-k3s`](https://github.com/yardbirdsax/home-k3s) repo ([`cluster/k3s01-argocd/twisty/README.md`](https://github.com/yardbirdsax/home-k3s/blob/trunk/cluster/k3s01-argocd/twisty/README.md)) holds that cluster's secrets, sync order and Cloudflare Tunnel steps. It follows this runbook; follow its steps for that cluster and use this page for everything else.
