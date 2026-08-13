# 3. This plugin observes, and its only actions are reads

Date: 2026-08-13

## Status

Accepted

## Context and Problem Statement

The obvious action for a registry plugin is deleting a tag.

It is the thing people actually want, registries fill up, and an agent that can say "this tag is six versions behind and nothing pulls it" is one step from being able to do something about it.
[ADR-0015](https://github.com/NerdsWhoFish/dusk/blob/main/adr/0015-plugin-actions-and-events.md) exists precisely so that a plugin can offer something dangerous safely: declare it destructive, require a proof token, and let a human approve it.

So the question is not whether Dusk could be trusted to gate the action.
It is whether the action can be built at all with the meaning its name implies.

It cannot, and the reason is in the protocol rather than in the safety model.

**The OCI Distribution API has no operation that deletes a tag.**
It has `DELETE /v2/<name>/manifests/<digest>`, which deletes the manifest.
Every tag pointing at that manifest disappears with it.

That is not a rare edge.
It is the normal state of a release: `latest` and `0.16.0` in a repository observed for this work resolve to the same digest, as they do in essentially every project that tags a release and moves `latest` to it.
An agent asked to "delete the old 0.14.1 tag" would find that `0.14.1` and some other tag share a digest and remove both, and the destructive class would have been declared correctly on an action that still did more than the human approving it believed.

Some registries do have a real per-tag delete.
Harbor has one in `/api/v2.0/`.
That makes it worse rather than better: the same declared action would delete one tag on Harbor and every tag on a digest everywhere else, and an operator would learn which by doing it.

There is also a second problem that a cap creates.
[ADR-0002](0002-a-repository-is-the-entity.md) carries five tags out of however many exist, which is what keeps the catalog searchable and leaves a real question unanswered: what about the other 1380.

## Considered Options

1. **Declare `delete_tag` as destructive**, with `proof_from` set, and document that it deletes by digest.
2. **Declare `delete_tag` only when a vendor API with real per-tag deletion is configured.**
3. **Declare no actions at all.**
4. **Declare read-only actions** that reach what the cap left out, and nothing that writes.

## Decision Outcome

Chosen: **option 4**.

Two actions, both `ACTION_CLASS_READ_ONLY`, both applying to an `image`:

- `list_tags` returns every tag in the repository, optionally filtered, including the ones the catalog does not carry.
- `inspect_tag` reads one tag in full: what it points at, the platforms it was built for, and what it weighs. The tag need not be one the catalog carries.

Neither takes a proof token, because neither writes.
Together they are the escape hatch that makes capping honest: the catalog holds what is worth holding, and anything it left out is one question away.

Deleting is not declared.
Not gated, not disabled by default, not present.

## Consequences

### Good

- No approval flow can be wrong, because there is nothing to approve. The class of every action is trivially correct.
- Nothing this plugin can be asked to do is unrecoverable, so a stolen credential with `pull` scope is the whole blast radius.
- The cap stops being lossy in practice. "Show me every tag" and "what is in this one" are answerable without changing what the catalog carries.
- Read credentials are enough. A registry robot account with `pull` and nothing else runs this plugin completely, which is a materially better thing to hand out than one with delete rights.

### Bad

- The thing people want is not here. Registry pruning is a real job and this plugin will not do it, so somebody still needs a retention policy somewhere else.
- A read-only action is a slightly odd thing to declare, since Dusk denies actions until they are enabled and an operator has to turn on something that cannot hurt them.
- If a later version adds a Harbor-only per-tag delete, that action will exist on some configurations and not others, which is exactly the inconsistency this decision avoids today and would then have to argue for.

### Rejected because

- A destructive `delete_tag` was rejected because the class would be right and the name would be a lie. The safety model asks a human to approve what the description says, and no description of "deletes this tag and any other tag sharing its digest, which is usually `latest`" is one somebody reads carefully at three in the morning.
- A vendor-conditional delete was rejected because an action whose semantics depend on which registry it lands on is worse than no action. The operator's mental model would be formed on whichever they used first.
- Declaring nothing at all was rejected because it leaves the cap indefensible. Carrying five tags out of 1385 is only reasonable if the other 1380 are still reachable, and a read-only action is how they are.
