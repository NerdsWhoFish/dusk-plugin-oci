# dusk-plugin-oci

Observes container registries for [Dusk](https://github.com/NerdsWhoFish/dusk) through the OCI Distribution API.

One plugin reads Harbor, GHCR, Docker Hub, GitLab, ECR, Artifactory, Zot and a plain `registry:2`, because all of them implement the same `/v2/` endpoints.
Where a registry has a richer API of its own, it is an opt-in enhancement that adds fields rather than a second code path ([ADR-0001](adr/0001-oci-distribution-api-first.md)).

## The problem this plugin is mostly about

A registry holds an unbounded number of tags and almost all of them are noise.
`library/postgres` on Docker Hub has 1385.
A catalog that emitted one entity per tag would drown every other source in the estate, and a catalog where one source owns most of the entities is one where search stops working.

So **a repository is the entity and a tag is not** ([ADR-0002](adr/0002-a-repository-is-the-entity.md)).
`library/postgres` is one entity that says it has 1385 tags and carries five of them.

Which five is decided from the tag list alone, without asking the registry anything extra:

1. **Pinned tags**, `latest` by default, whatever the limit says. It is the tag most things actually pull and it is never the highest version.
2. **The highest versions**, by semantic version precedence, so `1.10.0` beats `1.9.0` and `2.0.0` beats `2.0.0-rc.2`. A version needs at least two components: a bare `3` is a moving pointer and `20260805` is a date that would outrank every real version if it were read as a major.
3. **The lexical tail**, if there is still room, which puts the newest date-shaped tag first in a repository that has no versions at all.

Nothing in that depends on the order the registry returned, which matters: the specification asks for lexical order, Docker Hub obliges and GHCR does not.

The cost of reading a repository is therefore flat in how many tags it holds.
A 1385 tag repository takes the same few seconds as a one tag repository.

## What it observes

**`image_registry`**, one per configuration.
The host, which API answered, how many repositories it read, and whether it found them itself or was told.

**`image`**, one per OCI repository.
Everything below is about the primary tag, which is the pinned one where there is one and the highest version otherwise.

| Attribute | What it is |
| --- | --- |
| `reference` | The pullable `host/repository` |
| `tag`, `digest` | The primary tag and what it points at now |
| `platforms` | Where it runs, for example `linux/amd64, linux/arm64` |
| `size`, `size_bytes` | What the registry stores for that tag across **every** platform, which is more than one pull transfers |
| `created` | Build time, from a manifest annotation or the config blob |
| `pushed` | When it reached the registry. Vendor API only |
| `version`, `revision`, `source`, `licenses` | From the standard `org.opencontainers.image.*` annotations and labels |
| `artifact` | `image`, `helm chart`, `sbom` and so on. A registry holds more than images now |
| `attested` | Whether a build attestation rides along with the image |
| `tag_count`, `tags`, `capped` | How many tags exist, which are carried, and whether anything was left out |
| `tag_detail` | Every carried tag with its own digest, platforms and size |

Plus one relation, `hosted_on`, from each image to its registry.

An image also carries `source`, the repository it was built from, as a URL rather than as a relation.
Turning that URL into a catalog ref would mean guessing the namespace somebody else's plugin used, and a relation pointing at a ref that does not exist looks like knowledge while being none.

**Architecture is a first-class attribute** because an amd64-only image is a real thing to be bitten by, and the registry knows and will not volunteer it.
Note that a multi-platform index also carries BuildKit attestation manifests as children with the platform `unknown/unknown`.
This plugin leaves them out of `platforms` and reports their presence as `attested` instead, which is what they actually are.

## What it does

Two actions, both `ACTION_CLASS_READ_ONLY`.
They exist because the tag cap is only honest if what it left out is still reachable.

| Action | What it does |
| --- | --- |
| `list_tags` | Every tag in the repository, optionally filtered, including the ones the catalog does not carry |
| `inspect_tag` | One tag in full: digest, platforms, size, artifact type. It need not be a tag the catalog carries |

**Nothing here writes.**
The tempting action is deleting a tag, and the Distribution API has no operation that does it.
`DELETE /v2/<name>/manifests/<digest>` deletes the manifest and every tag pointing at it, and `latest` shares a digest with a release tag in almost every project, so a correctly declared destructive action would still do more than the human approving it believed.
[ADR-0003](adr/0003-observe-only.md) is the argument in full.

A read credential is therefore all this plugin ever needs.

## Configuring it

| Field | What it is |
| --- | --- |
| `registry` | The host, with a port if it uses one, such as `ghcr.io` or `registry.example.com:5000`. No scheme, no path |
| `repositories` | Comma separated. Leave empty to ask the registry to list its own |
| `username`, `password` | Empty reads anonymously. The password is sensitive and never read back |
| `tag_limit` | How many tags each repository contributes. Five by default |
| `pinned_tags` | Carried whatever the ranking says. `latest` by default |
| `vendor_api` | `harbor` also reports push time and a precomputed size. `none` by default |
| `plain_http` | For a registry reached without TLS |
| `namespace` | What refs are namespaced by. Defaults to the registry host |

Two configurations naming the same `registry` queue behind each other, one run at a time, because a registry is one quota and a public one is metered per address rather than per credential.

### Leaving `repositories` empty does not always work

`/v2/_catalog` is optional in the specification, and the two largest registries decline it.
GHCR answers 403 and Docker Hub answers 401, whatever credentials are presented.
Harbor and a plain `registry:2` implement it, with `Link` header pagination.

So for a public registry, name the repositories.
For a private one, discovery usually works.

### Authenticating

Credentials go out as Basic first.
If the registry answers 401 with a bearer challenge, the challenge's token endpoint is asked for a token with the scope this plugin wanted, and the token is held for the rest of the run.

Basic goes first deliberately.
Harbor builds its token realm from the request `Host`, so a Harbor reached by any name but its own advertises a token endpoint that does not resolve, and Basic works there regardless.

For GHCR, any username works with a personal access token as the password.

## What it costs

Per run: one request per catalog page, one tag list per repository, one manifest per carried tag, then for the primary tag one manifest per platform and one config blob.

A repository carrying five tags of a two-platform image is about ten requests.
None of it scales with how many tags the repository holds, which is the entire point of [ADR-0002](adr/0002-a-repository-is-the-entity.md).

## Two things that will surprise you

**Reading a manifest is a pull.**
`GET /v2/<name>/manifests/<reference>` is the first request `docker pull` makes, so a registry that records pull times records this plugin.
Measured against a Harbor that had been idle since June: after one run, all three repositories reported a pull time of the second the run happened.
That is why this plugin reads Harbor's `pull_time` and refuses to publish it ([ADR-0004](adr/0004-no-last-pulled.md)), and why the pull times you see in a Harbor UI will look fresher than they are once this is running.
Every registry client has this property, including `docker`, `crane` and `skopeo`.

**Annotations live in two places.**
A Helm chart puts `org.opencontainers.image.*` on the manifest.
A container image built by BuildKit puts them in the config blob as `Labels` and leaves the manifest bare.
This plugin reads the manifest first and falls back to the config blob, and reads no config blob at all for an artifact that is not an image, because a chart keeps chart metadata where an image keeps a config.

## Working here

```bash
make check   # vet + a cgo-free build + go test -race, what CI runs
make build   # bin/dusk-plugin-oci
```

`make live` reads a real registry, because auth, tag ordering and the shape of an index all vary by vendor and no fake proves any of them.
It asserts nothing about the contents and skips without a target.

```bash
OCI_REGISTRY=ghcr.io OCI_REPOSITORIES=owner/image \
OCI_USERNAME=anything OCI_PASSWORD=$TOKEN make live
```
