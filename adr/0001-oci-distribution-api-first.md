# 1. Read the OCI Distribution API, not a vendor's

Date: 2026-08-13

## Status

Accepted

## Context and Problem Statement

Every registry answers two different APIs.

There is the OCI Distribution API, the `/v2/` endpoints that `docker pull` speaks, which every registry implements because a registry that does not is not a registry.
Then there is whatever the vendor built on top: Harbor's `/api/v2.0/`, the Docker Hub web API, the GitHub Packages API, the ECR API.

The vendor APIs are richer, and not by a little.
Harbor hands back a repository's whole artifact list in one request, with each artifact's digest, total size, platform list, push time and pull time already assembled.
Getting the same facts through `/v2/` takes a tag list, a manifest per tag, a manifest per platform to add up a size, and a config blob to find a build time, and two of those numbers are not available at all.

So the tempting design is a plugin per registry, each written against the API that actually answers the question.
The problem is that there is no end to that list, and a catalog that only understands the registries somebody has written an adapter for is a catalog that cannot see most of an estate.

## Considered Options

1. **Read `/v2/` only.** One code path, every registry, and accept the facts it cannot carry.
2. **Read the vendor API where one exists**, with `/v2/` as the fallback for registries nobody has adapted.
3. **Read `/v2/` as the primary path, with a vendor API as an opt-in enhancement** that adds fields rather than replacing the read.
4. **One plugin per registry**, each free to use whatever its vendor offers.

## Decision Outcome

Chosen: **option 3**.

Every fact the catalog needs to identify an image comes from `/v2/`: the repository list where the registry offers one, the tags, the manifest, the digest, the platforms, the annotations, the config labels.
A configuration may additionally name a vendor API, which today means Harbor, and that API is only ever asked for fields `/v2/` has no equivalent of.
It is one enum field, defaulting to none, and turning it off changes what the catalog knows rather than whether the plugin works.

Concretely, the Harbor path contributes a tag's push time and a precomputed artifact size.
Everything else about a Harbor image is read the same way a GHCR image is.

The honest argument for the vendor path is stronger than "it is faster", and it is worth stating because it is the argument that nearly won.
Push time does not exist in the Distribution API in any form.
Neither does size: the `size` in an index entry is the size of the child manifest document, not of the image, so a plugin that reports it is reporting a few kilobytes and calling it a container.
Those are not conveniences the vendor added, they are facts the standard has no field for.

## Consequences

### Good

- One implementation reaches Harbor, GHCR, Docker Hub, GitLab, ECR, Artifactory, Zot and a plain `registry:2`, because all of them implement the same specification.
- A registry nobody has ever heard of works on the day it ships, with no adapter and no release.
- The vendor path cannot rot the primary one: if Harbor changes its API, Harbor images lose two attributes and stay in the catalog.
- Testing is one fake registry rather than a fake per vendor.

### Bad

- The plugin pays more requests for less information. Reading one multi-platform tag fully costs a manifest, a manifest per platform, and a config blob, where Harbor would have answered all of it in one call.
- Two fields are simply absent from most registries. An image on GHCR has no push time, and nothing in this design will ever give it one.
- The vendor interface is a second code path with a second failure mode, and it is exercised by whoever happens to run Harbor rather than by everybody.
- Some facts are not reachable at any price. See [ADR-0004](0004-no-last-pulled.md), where reading through `/v2/` actively destroys the field a vendor API would have supplied.

### Rejected because

- Reading `/v2/` only was rejected because it makes the plugin worse on the one registry where it is easy to be better, for the sake of a purity nobody benefits from. An optional field is not a fork.
- Preferring the vendor API was rejected because it inverts which path is tested. The fallback becomes the code nobody runs, and the code nobody runs is the code that is broken.
- A plugin per registry was rejected because the marketplace would fill with near-identical plugins that drift, and because the fifth registry always arrives after the fourth plugin was written. The whole point of a standard API is that it is the one thing that does not need a plugin per vendor.
