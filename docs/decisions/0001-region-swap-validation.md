# 0001: How the region swap validates a new Overpass database

- Status: Proposed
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

### A. Check one point per region
Before merging, read each downloaded extract's bounding box and query a box at its center. Require every region to return ways.

- Pros: checks that every region imported, not just one. Uses data we already have.
- Cons: a region's box center can lie outside the region (for example Louisiana, Michigan, parts of Maryland), which brings the same false negative back. More code: per-part boxes, a loop, and several queries.

### B. Count highways over the whole merged box
Run `way["highway"](bbox);out count` over the full bounding box instead of a small box.

- Pros: simplest change. No assumption about the shape of the data. Region-agnostic.
- Cons: counting every way in a large extract took over a minute in testing, so it can hit the 60s timeout or the 512 MB limit and fail a good database. Raising the limits makes the build slower. A box that is mostly empty still passes.

### C. Query a point taken from the data
Pick a real highway location from the merged extract (for example the first node of the first highway way) and query a small box around it.

- Pros: the point is always inside the data, so no geography false negatives. One query, fast. Region-agnostic. Still proves the new database answers a query and has ways.
- Cons: one extra osmium pass to find a point, which must stop early so it doesn't scan the whole file. It checks one place, so a database missing a whole region could still pass. Needs a prototype to confirm the osmium command is quick on a 2 GB extract.

### D. Check files and counts instead of querying
Compare the new database's files to the old one (non-zero `ways.bin`, size within some ratio of the old database), or compare way counts with `osmium fileinfo -e`.

- Pros: instant, no Overpass query, no geometry. 
- Cons: doesn't prove the database can answer queries. A size ratio breaks when a region set is made much smaller or larger on purpose, so it needs a tuned threshold. `fileinfo -e` counting is a full pass over the extract.

### E. Remove the check
- Pros: no false negatives, least code.
- Cons: nothing stops a database with no roads from being swapped in over a working one. The old database is kept as `db-old`, so recovery is a manual rollback, and the app would serve empty results until someone notices.

## Recommendation

Option C, with Option A's per-region idea left for later if a missing-region failure ever shows up. It removes the false negative at its cause (the point is no longer guessed from geometry), stays cheap, and keeps the empty-database protection.

Before implementing, prototype the point-picking step on a full merged extract and record how long it takes. If it isn't fast, fall back to Option B with a larger query timeout.

## Consequences

- The `validation` step in `geo-region-swap.yaml` changes. No values or Job naming change.
- Region sets with non-contiguous or oddly shaped areas can be swapped without a manual step.
- This record should be updated to `Accepted` or `Superseded` once an option is chosen.
