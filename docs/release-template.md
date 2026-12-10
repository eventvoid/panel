# Release notes template

The release is created by CI with generated notes: a list of merged pull
requests. The panel shows the release body as the changelog on its Updates page,
so prepare the part above that list by hand. Wait for the tag workflow to
publish and verify the image signature and create the release. Then run
`gh release edit vX.Y.Z --notes-file <file>` with your notes followed by the
generated `## What's Changed` list.

Delete a section that has nothing to say. Do not leave it empty.

CI signs the image index for each release tag using GitHub Actions OIDC.
To verify an image, use its digest and the exact workflow identity for
the release tag:

```sh
cosign verify \
  --certificate-identity 'https://github.com/modularnost/panel/.github/workflows/ci.yml@refs/tags/vX.Y.Z' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' \
  'ghcr.io/modularnost/panel@sha256:<digest>'
```

```markdown
## Highlights

- What a user can do now that they could not before, one line each.

## Breaking changes

- A URL, an environment variable, a label or an API field that changed or
  went away, and what to use instead.

## Upgrading

- Migrations only go forward: take a copy of the database volume first.
- Anything the user must do by hand: re-run `scripts/install.sh`, a new
  variable, a placement constraint.

## What's Changed
<the generated list>
```

`Breaking changes` is checklist item 5 in [CONTRIBUTING.md](../CONTRIBUTING.md):
a release with a migration or a breaking change does not go out without it.
