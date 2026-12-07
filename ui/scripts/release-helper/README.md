# Desktop release helper

The release planner owns the desktop and helper tag histories. Product ownership
is defined in `projects.yml`; only the desktop application is shipped.

```sh
pnpm -F @camber/release-helper find-version plan desktop --channel nightly --ref HEAD
pnpm -F @camber/release-helper find-version plan-helper --ref HEAD
pnpm -F @camber/release-helper test:unit
```

The desktop workflow supplies the destination, tag prefix and `--create-lineage`
when planning the first release. It uses `--baseline-version 1.0.0` when there
are no desktop tags. The CLI also accepts an exact `--version`. Published tags
are immutable and retries verify source SHA and metadata. Preview versions have
odd minor numbers, and stable versions have even minor numbers. Helper releases
increment independently under `helper/v*` when the runtime paths listed in
`projects.yml` differ from the helper tag in the release commit's history.
See the root `RELEASING.md` for build and publication requirements.
