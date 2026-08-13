# 4. Do not report when an image was last pulled

Date: 2026-08-13

## Status

Accepted

## Context and Problem Statement

"What is actually pulled" is the most useful thing a registry knows.

It is what separates an image somebody depends on from one that has sat there since a migration in 2023, and it is the fact that makes a retention decision possible.
The OCI Distribution API has no field for it, but Harbor does: every artifact and every tag carries a `pull_time`, and reading it costs one request.

So the design wrote itself.
Read `pull_time` through the vendor path added in [ADR-0001](0001-oci-distribution-api-first.md), carry it as an attribute, done.

It was built, it worked, and then the numbers were checked against a Harbor that had been sitting untouched.

Before the ingester ran, three repositories reported pull times from June.
After it ran, all three reported the same second: the second the ingester ran.

**Reading a manifest is a pull.**
`GET /v2/<name>/manifests/<reference>` is the first request `docker pull` makes, and a registry that counts pulls counts it.
There is no read-only way to look at a manifest, because looking at a manifest is what pulling means.
`crane`, `skopeo` and every other registry client do the same thing.

Dusk observes on a poll floor by design ([ADR-0006](https://github.com/NerdsWhoFish/dusk/blob/main/adr/0006-reconcile-triggering.md)).
So a plugin publishing `pull_time` publishes the time of its own most recent observation, forever, on every image it watches.
The field would be perfectly stable, perfectly fresh, and would describe nothing but the plugin.

Worse, it would degrade the underlying data for everybody else.
A human opening Harbor to decide what to prune would find every image pulled minutes ago, because a catalog was looking at them.

## Considered Options

1. **Publish `pull_time` as read.**
2. **Publish it with a caveat**, in the help text and the description, saying the plugin's own reads count.
3. **Read Harbor's `pull_time` before touching any manifest**, so the value predates this run.
4. **Stop reading manifests when a vendor API can answer instead**, so the plugin never pulls at all.
5. **Do not publish it.**

## Decision Outcome

Chosen: **option 5**.

The Harbor client reads `push_time` and `size` and ignores `pull_time`.
No attribute, no view field, nothing in the entity.

The README says why, because an operator who knows Harbor has the field will otherwise assume it was missed.

## Consequences

### Good

- The catalog contains no field that describes the catalog rather than the estate.
- A value nobody can trust is worse than an absent one, and this removes the only candidate for that in the plugin.
- It is consistent with the other thing this plugin declines to emit: a relation to an entity ref it would have to guess. Both are cases where plausible-looking knowledge is worse than a gap.

### Bad

- The most valuable question a registry can answer stays unanswered. Nothing else in the catalog says an image is unused.
- The plugin still pollutes `pull_time` in Harbor itself every time it runs, which is unavoidable and now undisclosed by the catalog. Somebody reading Harbor's UI will see fresh pull times and not know why. The README says so; the UI cannot.
- The vendor path now carries two fields where it might have carried three, which weakens the case for having it at all.

### Rejected because

- Publishing it as read was rejected because it is false within one poll interval.
- A caveat was rejected because a caveat lives in help text and the value lives in the catalog, and only one of those gets read by an agent deciding whether an image is dead.
- Reading before the manifests was rejected because it only buys one interval. The second poll reports the first poll, which is the same lie with an extra step.
- Answering entirely from the vendor API was rejected because it inverts which path is primary, which [ADR-0001](0001-oci-distribution-api-first.md) settled, and it only ever works on Harbor. It is the one option here that could genuinely deliver the field, and it would deliver it for one registry while making the plugin's main code path the one nobody exercises.
