package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nyanex/internal/worker"
)

const maxChatFrame = 12 << 20 // 8 MiB plus base64, text and JSON

type chatImages string

// Keep originals and small previews outside the transcript. Only IDs minted
// here and referenced by the selected chat can be opened from the desktop.
func (dir chatImages) store(chat string, data []byte) (string, string, error) {
	invalid := errors.New("Use a valid PNG or JPEG up to 8 MiB, 8192 pixels per side and 16 megapixels.")
	if len(data) > worker.MaxImageBytes {
		return "", "", invalid
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width < 1 || cfg.Height < 1 ||
		cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 4096*4096 {
		return "", "", invalid
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", "", invalid
	}
	scale := min(1., 512./float64(cfg.Width), 320./float64(cfg.Height))
	thumb := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(cfg.Width)*scale)), max(1, int(float64(cfg.Height)*scale))))
	for y := range thumb.Rect.Dy() {
		for x := range thumb.Rect.Dx() {
			thumb.Set(x, y, src.At(x*cfg.Width/thumb.Rect.Dx(), y*cfg.Height/thumb.Rect.Dy()))
		}
	}
	var preview bytes.Buffer
	folder := filepath.Join(string(dir), chat)
	id := newID()
	path := filepath.Join(folder, id)
	if thumb.Opaque() {
		err = jpeg.Encode(&preview, thumb, &jpeg.Options{Quality: 88})
	} else {
		err = png.Encode(&preview, thumb)
	}
	if err != nil || os.MkdirAll(folder, 0700) != nil ||
		writePrivate(path, data) != nil || writePrivate(path+".preview", preview.Bytes()) != nil {
		os.Remove(path)
		return "", "", errors.New("Cannot save the image on the receiver.")
	}
	return id, "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

func (dir chatImages) discard(chat string, ids []string) {
	for _, id := range ids {
		path := filepath.Join(string(dir), chat, id)
		os.Remove(path)
		os.Remove(path + ".preview")
	}
}

func (dir chatImages) attach(chat string, images [][]byte) (ids, urls []string, err error) {
	for _, data := range images {
		id, url, err := dir.store(chat, data)
		if err != nil {
			dir.discard(chat, ids)
			return nil, nil, err
		}
		ids, urls = append(ids, id), append(urls, url)
	}
	return ids, urls, nil
}

func (dir chatImages) emit(send func(object), chat, id string, full bool) {
	path := filepath.Join(string(dir), chat, id)
	if !full {
		path += ".preview"
	}
	data, _ := os.ReadFile(path)
	send(object{"kind": "image", "chat": chat, "id": id, "full": full, "data": data})
}

func (c *conversation) hasImage(id string) bool {
	return c != nil && slices.ContainsFunc(c.Messages, func(m message) bool { return slices.Contains(m.Images, id) })
}

func decodeGeneratedImage(result string) ([]byte, error) {
	if strings.HasPrefix(result, "data:image/") {
		_, result, _ = strings.Cut(result, ";base64,")
	}
	return base64.StdEncoding.DecodeString(result)
}
