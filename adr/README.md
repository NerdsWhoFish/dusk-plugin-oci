# Architecture Decision Records

Decisions are recorded as [MADR](https://adr.github.io/madr/) records: context, considered options, decision, and consequences both good and bad.

**The value is the rejected alternatives and the reasoning**, not the decision itself.
That is what stops the same argument happening again in six months.

## Index

| # | Decision | In one line |
| --- | --- | --- |
| [0001](0001-oci-distribution-api-first.md) | Read the OCI Distribution API, not a vendor's | `/v2/` is the primary path so one plugin serves every registry; a vendor API is an opt-in enhancement adding fields the standard has no room for |
| [0002](0002-a-repository-is-the-entity.md) | A repository is the entity, a tag is not | A registry can outproduce every other source in the estate, so entity count follows repositories and a bounded, order-independent rule picks which tags ride along |
| [0003](0003-observe-only.md) | This plugin observes, and its only actions are reads | The Distribution API cannot delete one tag, only a manifest and every tag on it, so deletion is not declared and two read-only actions reach past the tag cap instead |
| [0004](0004-no-last-pulled.md) | Do not report when an image was last pulled | Reading a manifest is a pull, so a polling plugin publishing "last pulled" would publish its own observation time forever |
