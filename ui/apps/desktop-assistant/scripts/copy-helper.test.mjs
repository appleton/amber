import assert from "node:assert/strict";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { buildRemoteHelperManifest, parseChecksum } from "./remote-helper-manifest.mjs";

const repository = "appleton/camber";
const tag = "helper/v0.0.433";
const downloadBase = `https://github.com/${repository}/releases/download/${tag}`;
const releaseApi = `https://api.github.com/repos/${repository}/releases`;
const hash = "abcdef0123456789".repeat(4);
const darwinHelper = "camber-helper-darwin-arm64";
const linuxCLI = "camber-cli-linux-amd64";
const archive = `${darwinHelper}.tar.gz`;
const checksumLine = `${hash}  ${archive}`;

test("accepts a sha256sum line with or without its newline", () => {
  for (const ending of ["", "\n", "\r\n"]) {
    assert.equal(parseChecksum(`${checksumLine}${ending}`, archive), hash);
  }
});

test("rejects malformed checksums and checksums for a different file", () => {
  for (const line of [
    `g${checksumLine.slice(1)}`,
    `${hash.toUpperCase()}  ${archive}`,
    `${hash.slice(1)}  ${archive}`,
    `${hash} ${archive}`,
    `${hash}\t${archive}`,
    `${hash}  ${linuxCLI}.tar.gz`,
    `${checksumLine} `,
    `${checksumLine}\n\n`,
    `${checksumLine}\n${checksumLine}`,
  ]) {
    assert.throws(() => parseChecksum(line, archive), /Invalid checksum/);
  }
});

test("reads staged assets offline and orders entries by binary name", async (t) => {
  const artifactDir = await mkdtemp(join(tmpdir(), "remote-helper-runtime-"));
  t.after(() => rm(artifactDir, { recursive: true, force: true }));
  const mlx = "camber-mlx-sidecar-darwin-arm64";
  await writeFile(join(artifactDir, `${mlx}.checksum`), "Ignored sidecar checksum\n");
  await writeFile(join(artifactDir, `${darwinHelper}.checksum`), `${checksumLine}\n`);
  await writeFile(join(artifactDir, archive), "Archive data");
  const options = { repository, tag, artifactDir, fetchImpl: unexpectedFetch };

  assert.deepEqual(await buildRemoteHelperManifest(options), expectedManifest(darwinHelper));

  const linuxHelper = "camber-helper-linux-arm64";
  for (const binary of [linuxHelper, linuxCLI]) {
    await writeFile(join(artifactDir, `${binary}.checksum`), `${hash}  ${binary}.tar.gz\n`);
  }
  const manifest = await buildRemoteHelperManifest(options);
  assert.deepEqual(manifest, expectedManifest(linuxCLI, darwinHelper, linuxHelper));
  assert.deepEqual(Object.keys(manifest.assets), [linuxCLI, darwinHelper, linuxHelper]);

  await writeFile(join(artifactDir, "camber-cli-linux-arm64.tar.gz"), "Missing checksum");
  await assert.rejects(buildRemoteHelperManifest(options), /camber-cli-linux-arm64\.checksum/);
});

test("returns a null release and empty asset map for a local helper", async () => {
  assert.deepEqual(await buildRemoteHelperManifest({ repository, fetchImpl: unexpectedFetch }), {
    schemaVersion: 1,
    repository,
    tag: null,
    version: null,
    assets: {},
  });
});

test("gets the release by its encoded tag and downloads checksums only", async () => {
  const calls = [];
  const manifest = await buildRemoteHelperManifest({
    repository,
    tag,
    token: "test-token",
    async fetchImpl(url, { headers }) {
      calls.push(url);
      assert.equal(headers.Authorization, "Bearer test-token");
      switch (url) {
        case `${releaseApi}/tags/helper%2Fv0.0.433`:
          assert.equal(headers.Accept, "application/vnd.github+json");
          return Response.json({
            assets: [
              { name: archive, id: 1 },
              { name: `${darwinHelper}.checksum`, id: 2 },
              { name: `${linuxCLI}.tar.gz`, id: 3 },
              { name: `${linuxCLI}.checksum`, id: 4 },
              { name: "camber-whisper-server-darwin-arm64.tar.gz", id: 5 },
            ],
          });
        case `${releaseApi}/assets/2`:
          assert.equal(headers.Accept, "application/octet-stream");
          return new Response(`${checksumLine}\n`);
        case `${releaseApi}/assets/4`:
          assert.equal(headers.Accept, "application/octet-stream");
          return new Response(`${hash}  ${linuxCLI}.tar.gz\n`);
        default:
          return unexpectedFetch(url);
      }
    },
  });
  assert.deepEqual(manifest, expectedManifest(linuxCLI, darwinHelper));
  assert.deepEqual(calls, [
    `${releaseApi}/tags/helper%2Fv0.0.433`,
    `${releaseApi}/assets/4`,
    `${releaseApi}/assets/2`,
  ]);
});

test("fails when a published archive has no checksum asset", async () => {
  await assert.rejects(
    buildRemoteHelperManifest({
      repository,
      tag,
      async fetchImpl(url) {
        assert.equal(url, `${releaseApi}/tags/helper%2Fv0.0.433`);
        return Response.json({ assets: [{ name: archive }] });
      },
    }),
    /Missing checksum camber-helper-darwin-arm64\.checksum/,
  );
});

function expectedManifest(...binaries) {
  return {
    schemaVersion: 1,
    repository,
    tag,
    version: "0.0.433",
    assets: Object.fromEntries(
      binaries.map((binary) => [
        binary,
        {
          archive: `${binary}.tar.gz`,
          binary,
          sha256: hash,
          url: `${downloadBase}/${binary}.tar.gz`,
        },
      ]),
    ),
  };
}

function unexpectedFetch(url) {
  assert.fail(`Unexpected fetch: ${url}`);
}
