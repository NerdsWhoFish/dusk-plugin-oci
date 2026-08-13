# 2. A repository is the entity, a tag is not

Date: 2026-08-13

## Status

Accepted

## Context and Problem Statement

A registry holds an unbounded number of tags and almost all of them are noise.

The numbers are not close.
One public repository on Docker Hub, `library/postgres`, has 1385 tags.
`library/alpine` has 220.
A modest private registry with forty repositories, each keeping a year of builds, is tens of thousands of tags.

That matters because of what a catalog is for.
A catalog earns its keep by being searchable: somebody types a word and finds the thing they meant.
A catalog where one source contributes most of the entities is a catalog where every search returns that source, and the answer somebody wanted is on page four.
This is not hypothetical, and it is the specific failure a registry is most likely to cause, because a registry can outproduce every other source in the estate without anybody deciding that it should.

So the question is not "how do we render tags nicely".
It is "what is the thing", and then "how many of them".

## Considered Options

1. **A tag is an entity.** `image:ghcr-io/dusk-0-16-0`, one per tag, relations back to a repository.
2. **An image, meaning a digest, is an entity.** Tags become attributes pointing at it.
3. **A repository is the entity.** Tags are attributes of it, bounded by a limit.
4. **A repository is the entity and a tag is one too**, but only for tags a cluster actually references.

## Decision Outcome

Chosen: **option 3**, with two kinds: `image_registry` for a configured registry, and `image` for one OCI repository.

A repository entity carries the primary tag's digest, platforms, size, build time and labels as flat attributes, the full list of carried tags as a nested attribute, and the total tag count so the catalog says out loud what it left behind.

**Which tags are carried is decided without asking the registry anything extra.**
Pinned tags first, defaulting to `latest`, whatever the limit says.
Then the highest versions, ranked by semantic version precedence.
Then, if there is still room, the lexical tail, which is what puts the newest date-shaped tag first in a repository that has no versions at all.
The limit defaults to five.

Two properties of that rule are load bearing.

It never trusts the order the registry returned.
The specification asks for lexical order, Docker Hub obliges, and GHCR returns `0.11.0, latest, 0.11.1, ..., 0.16.0`, which is neither.
A "most recent N" rule reading position would take the wrong five on GHCR and be right everywhere else, which is the worst kind of wrong.

It also never costs a request per tag.
Ranking happens on the tag list alone, and only the chosen tags are read.
So the cost of observing a repository is flat in the number of tags it holds, which is what makes a 1385 tag repository take the same three seconds as a one tag repository.

A version needs at least two components to count as one.
A bare `3` is a moving pointer like `latest`, and `20260805` is a date that outranks every real version when it is read as a major.

## Consequences

### Good

- The entity count scales with the number of repositories, which is a number somebody chose, rather than with the number of builds, which is a number CI chose.
- `library/postgres` becomes one entity, not 1385.
- Observing a repository costs a fixed handful of requests whatever its size, so the API budget does not depend on how busy CI has been.
- A repository is also the thing people name. Nobody says "we run `dusk:0.16.0`" when asked what they run; they say "we run dusk".
- A tag is a mutable pointer, and an entity whose identity is a mutable pointer has a history that is a lie. `image:x/app-latest` in March and in April are the same ref describing two different artifacts, with no way to tell from the catalog that anything happened.

### Bad

- The catalog cannot answer "which tags exist" from the catalog alone. It carries five and says there are 1385. [ADR-0003](0003-observe-only.md) is what makes that acceptable.
- Attributes about the primary tag read as attributes about the image, and they are not. A `platforms` of `linux/arm64` means the primary tag is arm64 only, not that every tag ever pushed was.
- Older carried tags get less detail than the primary one, because full detail costs a request per platform. Their size is empty rather than wrong, which is the right failure but still an inconsistency somebody will notice.
- Nothing relates an image to the workload running it. That relation is real and valuable and this plugin cannot see it, because a registry does not know who pulled from it.

### Rejected because

- A tag as an entity was rejected on arithmetic. Even at five tags per repository it multiplies the entity count by five for information that is already in one entity's attributes, and at no cap it is unbounded. It also gives an entity a mutable identity, which is worse than the count.
- A digest as an entity was rejected because a digest is unreadable and nobody searches for one. It solves the mutable identity problem and creates a worse discoverability one, and it still multiplies the count by however many builds are kept.
- Tags a cluster references was rejected because this plugin cannot see a cluster. It would need the catalog to tell it what to look for, which means a plugin reading the graph it is writing to, and there is no such call. It is the right answer for a future ingester that watches both, and it is not available here.
