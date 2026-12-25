# Twisty Helm chart

## Bundled Valhalla and Overpass

`geo.enabled` (default `true`) runs Valhalla and Overpass as StatefulSets next to
Twisty, ClusterIP only, importing every extract in `geo.regions` (default
`[north-america/us/pennsylvania]`) from Geofabrik on first start. Twisty stays not
ready (`/readyz`) until both answer. Set `geo.enabled=false` and `valhallaUrl` /
`overpassUrl` to use external services instead.

The data lives on PVCs (`persistence.storageClass`, or the cluster default).
Upgrades and rollbacks keep the volumes and never re-import: Valhalla writes a
`/data/.imported` marker and Overpass writes `/db/init_done`. `helm uninstall`
leaves the PVCs in place. `networkPolicy.enabled` defaults to false; turn it on
to restrict the two services to Twisty pods.

## Shared routes

`routes.bucket` and `routes.table` (an S3 bucket and a DynamoDB table) turn on the
Copy link feature; `routes.region` defaults to `us-east-1`. Leave them empty and
`/api/share` and `/r/<id>` answer 503. The AWS keys are not chart values: add
`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` to the `existingSecret`, and the
pod reads them as environment variables.

To use AWS web identity (OIDC federation) instead, set `routes.webIdentity.roleArn`
to the IAM role to assume, and `serviceAccountName` to the service account the
role trusts. The chart then projects a service-account token (audience
`routes.webIdentity.audience`, default `sts.amazonaws.com`) and sets
`AWS_ROLE_ARN` and `AWS_WEB_IDENTITY_TOKEN_FILE`; the Go AWS SDK default
credential chain picks them up, and the static key variables are not set.

### Measured Pennsylvania import

Geofabrik extract 336 MB, run in `kind` on an arm64 Docker VM:

| | Disk | Memory peak | Time |
|---|---|---|---|
| Valhalla (tiles) | 807 MB | about 6.7 Gi (import), 0.2 Gi serving | about 3 min plus download |
| Overpass | 40 Gi (`nodes.map` alone is 34 Gi) | 7.5 Gi (includes file cache) | about 21 min |

`values.yaml` uses 5Gi and 60Gi volumes and 7Gi and 8Gi memory requests. After
the first import the Valhalla request can be lowered.

### Refreshing the data

`twisty update` does not apply in-cluster. To refresh, delete the data and let
the first-start import run again (the maps are unavailable while it runs):

```sh
kubectl delete sts <release>-valhalla <release>-overpass
kubectl delete pvc data-<release>-valhalla-0 data-<release>-overpass-0
helm upgrade <release> <chart> --reuse-values   # recreates both and re-imports
```

### Changing regions

Edit `geo.regions`. The chart keeps the region set in a ConfigMap
(`<release>-geo-regions`) and, with `geo.regionSwap.enabled` (default true),
creates two Jobs for the new set, `<release>-region-swap-<hash>-<chart version>` (Overpass) and
`<release>-valhalla-region-swap-<hash>-<chart version>`. The chart version in
the name recreates a Job when a chart release fixes it (Job specs are immutable). Both build the new data on the serving
pod's own volume (same node) while the old data keeps serving, refuse to swap
in an empty result, and restart the Twisty Deployment after a real swap
so its in-memory tile cache is empty (a skipped run restarts nothing). Neither StatefulSet restarts when regions change
(they read the ConfigMap), and a re-run for the same set does nothing. A volume
with data but no `regions.sha` marker (every volume from before this feature)
makes the Job fail unless `geo.regionSwap.currentRegions` names the regions it
was built for: set it to the old regions in the same change that edits
`geo.regions`. Nothing is adopted automatically.

Overpass: builds `/db/db-new` with `geo.regionSwap.flushSize` (default 2, a 2Gi
memory limit; allow hours for large regions) and requires highway ways inside
the extract's bounding box (read from the header, or from the data when the header has none, as after a merge). The swap moves `/db/db` to `/db/db-old`,
waits for the Overpass pod to be Ready, moves the new data into place, records
`/db/regions.sha` and kills the dispatcher, which supervisord restarts on the new data. This is not zero
downtime: expect a few seconds of 502s from Overpass.

Valhalla: builds `/data/tiles-new` and `/data/admins-new.sqlite` (the build
peaked near 7Gi for Pennsylvania; `geo.regionSwap.valhallaResources` requests 1Gi
so it schedules beside the serving pod and limits it to 8Gi, so it needs about
8Gi of real free memory on that node and fails by itself, leaving the old tiles
serving, if it is larger) and requires
at least one tile. The swap moves `tiles` and `admins.sqlite` to `*-old`, moves
the new ones in, records `/data/regions.sha` and deletes the Valhalla pod,
because the service caches tiles it has read. Routing is unavailable for the
time the pod takes to restart.

The disk must hold both copies (the previous one stays as `db-old` /
`tiles-old` until the next swap). If a Job fails, the old data is still serving
but Git names the new regions: fix the cause and delete the Job.

Rollback (Overpass): `kubectl exec <release>-overpass-0 -- bash -c 'mv /db/db /db/db-new && mv /db/db-old /db/db'`,
kill the dispatcher the same way as the Job, set `/db/regions.sha` back, and
restart Twisty. Valhalla: move `tiles-old` and `admins-old.sqlite` back, set
`/data/regions.sha` back, delete the Valhalla pod and restart Twisty.
