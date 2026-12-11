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

To add or change regions, edit `geo.regions` and refresh the same way. Several
regions are merged with osmium into one PBF (Valhalla, via a `download` init
container) or one Overpass database, so size
the volumes and memory requests for the combined data.
