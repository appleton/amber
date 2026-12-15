import Foundation

// Standalone Foundation-only regression: compile alongside Catalog.swift.
// No model runtime, downloads, or live user directories are involved.
let fm = FileManager.default
let root = fm.temporaryDirectory.appendingPathComponent("amber-model-metadata-\(UUID().uuidString)")
defer { try? fm.removeItem(at: root) }
let model = root.appendingPathComponent("fixture/Model")
try fm.createDirectory(at: model, withIntermediateDirectories: true)
for name in ["config.json", "tokenizer.json", "model.safetensors"] {
    try Data("{}".utf8).write(to: model.appendingPathComponent(name))
}
let oldManifest = model.appendingPathComponent(legacyInstalledManifestFilename)
let newManifest = model.appendingPathComponent(installedManifestFilename)
try Data(#"{"name":"Saved legacy model","contextWindow":65536}"#.utf8).write(to: oldManifest)
assert(downloadedModelForRequestID("fixture/Model", modelsDirectory: root)?.name == "Saved legacy model")
assert(downloadedModelForRequestID("fixture/Model", modelsDirectory: root)?.contextWindow == 65536)
try Data(#"{"name":"Amber model","contextWindow":131072}"#.utf8).write(to: newManifest)
assert(downloadedModelForRequestID("fixture/Model", modelsDirectory: root)?.name == "Amber model")
assert(downloadedModelForRequestID("fixture/Model", modelsDirectory: root)?.contextWindow == 131072)
for name in [legacyDownloadMarkerFilename, downloadMarkerFilename] {
    let marker = model.appendingPathComponent(name)
    try Data("downloading".utf8).write(to: marker)
    assert(!isDownloadedModel(model))
    try fm.removeItem(at: marker)
    assert(isDownloadedModel(model))
}
let legacyMarker = model.appendingPathComponent(legacyDownloadMarkerFilename)
try fm.createSymbolicLink(atPath: legacyMarker.path, withDestinationPath: downloadMarkerFilename)
assert(isDownloadedModel(model), "a dangling compatibility marker is not an active download")
try Data("downloading".utf8).write(to: model.appendingPathComponent(downloadMarkerFilename))
assert(!isDownloadedModel(model))
print("PASS: legacy and Amber model manifests, precedence, and download markers")
