export function videoMimeType(path: string): string | undefined {
  switch (path.slice(path.lastIndexOf(".")).toLowerCase()) {
    case ".mp4":
    case ".m4v":
      return "video/mp4";
    case ".mov":
      return "video/quicktime";
    case ".webm":
      return "video/webm";
  }
}
