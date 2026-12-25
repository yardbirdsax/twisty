# 0001: How the region swap validates a new Overpass database

- Status: Accepted (option A)
- Issue: YOBR-193
- Code: `deploy/helm/twisty/templates/geo-region-swap.yaml` (`build` init container, "validation" step)

## Context

The region swap builds a new Overpass database in `/db/db-new` and only swaps it in if validation passes. Validation exists to refuse a database with no roads.

Today it takes the merged extract's bounding box, finds the center, and counts `highway` ways in a 0.2° box around that point. If the count is 0 the build fails and nothing is swapped.

A bounding box center is only inside the data when the regions are contiguous and roughly fill their box. For PA+MD+NC+TN the center is `37.44,-83.31` (eastern Kentucky), which none of the four states cover. The swap Job failed with `0 highway ways` after a 3h import of a good database. The database had roads: Nashville, Philadelphia, Raleigh and Baltimore returned 66k–103k highway ways each. We then swapped by hand.

## Decision drivers

- No false negatives for any region set we might configure (non-contiguous, odd shapes).
- Still catches an empty or broken database, which is the reason the check exists.
- Cheap to run: the build already takes about 3h, and Overpass queries here have a 60s timeout and 512 MB limit.
- Small change that fits the existing shell script in the chart.

## Options

### A. Sample a highway point from each extract before merging
Filter each downloaded extract to highways (`osmium tags-filter`), take the first highway way's first coordinate, and record it. After the import, query a box around every recorded point and require highway ways in each.

- Pros: every point is inside its region's data, so no geometry false negatives. Checks that every region imported. Needs no config and no change to `geo.regions`. Also lets us drop the slow whole-merge bounding-box scan.
- Cons: about a minute of extra osmium work per large extract (about 1 min for North Carolina, 33s for Maryland including download). A first-way point can land in a sparse corner, so it shows the region imported, not that it is well covered.

### B. Configure a known point for each region
Change `geo.regions` entries to carry a point on a road (for example a city center) and query around each one.

- Pros: strongest check, since the points are chosen. No osmium step.
- Cons: changes the `geo.regions` shape and schema. A region without a point must fail the render. A typo or off-road point fails a good build after about 3h.

### C. Count highways over the whole merged box
Run `way["highway"](bbox);out count` over the full bounding box instead of a small box.

- Pros: simplest change. No assumption about the shape of the data.
- Cons: counting every way in a large extract took over a minute in testing, so it can hit the 60s timeout or the 512 MB limit and fail a good database. A box that is mostly empty still passes.

## Decision

Option A. It removes the false negative at its cause, needs no maintained config, and checks every region. Tested in the live Overpass pod: the extraction step works on Maryland and North Carolina extracts and the resulting Maryland point returns 5,395 highway ways from the live API. B stays an option if we later want hand-picked, stronger checks.

## Consequences

- The `build` step in `geo-region-swap.yaml` changes (point per extract, new validation loop, merged-box scan removed). Values and Job naming do not change.
- Region sets with non-contiguous or oddly shaped areas can be swapped without a manual step.
