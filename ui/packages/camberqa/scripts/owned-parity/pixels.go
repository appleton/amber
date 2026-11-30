// Command pixels compares every common checkpoint with its main oracle.
// Missing captures and semantic differences are reported by compareRuns.
package main

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

type comparison struct {
	Mode              string
	Checkpoint        string
	Width             int
	Height            int
	DifferentPixels   int
	DimensionMismatch bool
}

func main() {
	root := os.Args[1]
	var results []comparison
	images, err := filepath.Glob(filepath.Join(root, "main-off", "*.png"))
	if err != nil {
		panic(err)
	}
	for _, path := range images {
		name := filepath.Base(path)
		before := decode(path)
		for _, mode := range []string{"branch-off", "branch-on"} {
			other := filepath.Join(root, mode, name)
			if _, err := os.Stat(other); os.IsNotExist(err) {
				continue
			}
			after := decode(other)
			bounds := before.Bounds().Union(after.Bounds())
			r := comparison{Mode: mode, Checkpoint: name, Width: bounds.Dx(), Height: bounds.Dy(), DimensionMismatch: before.Bounds() != after.Bounds()}
			for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
				for x := bounds.Min.X; x < bounds.Max.X; x++ {
					if !image.Pt(x, y).In(before.Bounds()) || !image.Pt(x, y).In(after.Bounds()) || color.NRGBA64Model.Convert(before.At(x, y)) != color.NRGBA64Model.Convert(after.At(x, y)) {
						r.DifferentPixels++
					}
				}
			}
			results = append(results, r)
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(results); err != nil {
		panic(err)
	}
}

func decode(path string) image.Image {
	f, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	i, err := png.Decode(f)
	if err != nil {
		panic(err)
	}
	return i
}
