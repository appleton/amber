import { readdir, readFile } from "node:fs/promises";
import { join } from "node:path";

// Releases before helper/v0.0.435 published Camber-named archives.
const remoteArchive = /^(?:amber|camber)-(?:helper|cli)-[^/]+\.tar\.gz$/u;
const archiveSuffix = ".tar.gz";
const checksumSuffix = ".checksum";

export function parseChecksum(line, archive) {
  const match = /^([0-9a-f]{64}) {2}([^\r\n]+)(?:\r?\n)?$/u.exec(line);
  if (match?.[2] !== archive) {
    throw new Error(`Invalid checksum for ${archive}: expected a SHA-256 line naming that archive`);
  }
  return match[1];
}

export async function buildRemoteHelperManifest({
  repository,
  tag,
  artifactDir,
  token,
  fetchImpl = fetch,
}) {
  if (!tag) return createManifest(repository, null, []);

  const { archives, readChecksum } = artifactDir
    ? await artifactDirectoryAssets(artifactDir)
    : await githubReleaseAssets({ repository, tag, token, fetchImpl });

  const checksums = await Promise.all(
    archives
      .filter((name) => remoteArchive.test(name))
      .sort()
      .map(async (archive) => {
        const binary = archive.slice(0, -archiveSuffix.length);
        return { archive, binary, checksum: await readChecksum(`${binary}${checksumSuffix}`) };
      }),
  );
  return createManifest(repository, tag, checksums);
}

function createManifest(repository, tag, checksums) {
  return {
    schemaVersion: 1,
    repository,
    tag,
    version: tag?.slice("helper/v".length) ?? null,
    assets: Object.fromEntries(
      checksums.map(({ archive, binary, checksum }) => [
        binary,
        {
          archive,
          binary,
          sha256: parseChecksum(checksum, archive),
          url: `https://github.com/${repository}/releases/download/${tag}/${encodeURIComponent(archive)}`,
        },
      ]),
    ),
  };
}

async function artifactDirectoryAssets(artifactDir) {
  const names = await readdir(artifactDir);
  // Discover checksum-only assets too, and catch any archive missing its checksum.
  const archives = new Set(
    names.map((name) =>
      name.endsWith(checksumSuffix)
        ? `${name.slice(0, -checksumSuffix.length)}${archiveSuffix}`
        : name,
    ),
  );
  return {
    archives: [...archives],
    readChecksum: (name) => readFile(join(artifactDir, name), "utf8"),
  };
}

async function githubReleaseAssets({ repository, tag, token, fetchImpl }) {
  const releaseApi = `https://api.github.com/repos/${repository}/releases`;
  const auth = token ? { Authorization: `Bearer ${token}` } : {};
  const response = await fetchGitHub(`${releaseApi}/tags/${encodeURIComponent(tag)}`, {
    ...auth,
    Accept: "application/vnd.github+json",
  });
  const { assets } = await response.json();
  const byName = new Map(assets.map((asset) => [asset.name, asset]));
  return {
    archives: [...byName.keys()],
    async readChecksum(name) {
      const asset = byName.get(name);
      if (!asset) throw new Error(`Missing checksum ${name} in ${repository} release ${tag}`);

      // GitHub's asset API supports authenticated downloads from private repositories.
      const checksum = token
        ? await fetchGitHub(`${releaseApi}/assets/${asset.id}`, {
            ...auth,
            Accept: "application/octet-stream",
          })
        : await fetchGitHub(asset.browser_download_url);
      return checksum.text();
    },
  };

  async function fetchGitHub(url, headers) {
    const response = await fetchImpl(url, { headers });
    if (!response.ok) {
      throw new Error(`Unable to fetch ${url}: GitHub returned HTTP ${response.status}`);
    }
    return response;
  }
}
