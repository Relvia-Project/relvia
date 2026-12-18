// SPDX-License-Identifier: GPL-3.0-or-later

package search

import (
	"path"
	"strings"
)

// Kind is a file type category, from the extension.
type Kind uint8

const (
	KindOther Kind = iota
	KindVideo
	KindAudio
	KindImage
	KindArchive
	KindDocument
	kindCount
)

var kindNames = [kindCount]string{"other", "video", "audio", "image", "archive", "document"}

func (k Kind) String() string {
	if k < kindCount {
		return kindNames[k]
	}
	return "other"
}

// ParseKind turns a kind name back into a Kind; ok is false if unknown.
func ParseKind(s string) (Kind, bool) {
	for i, n := range kindNames {
		if n == s {
			return Kind(i), true
		}
	}
	return KindOther, false
}

var extKinds = func() map[string]Kind {
	m := map[string]Kind{}
	add := func(k Kind, exts string) {
		for _, e := range strings.Fields(exts) {
			m[e] = k
		}
	}
	add(KindVideo, "mkv mp4 m4v avi mov wmv flv webm mpg mpeg m2ts mts ts vob ogv 3gp divx xvid rmvb")
	add(KindAudio, "mp3 flac ogg oga opus m4a m4b aac wav wma alac ape aiff aif mka mid midi dsf")
	add(KindImage, "jpg jpeg png gif bmp webp tif tiff heic heif raw cr2 nef arw dng svg psd ico avif")
	add(KindArchive, "zip rar 7z tar gz tgz bz2 tbz xz txz zst lz lzma cab iso img dmg r00 r01 001")
	add(KindDocument, "pdf epub mobi azw azw3 djvu doc docx odt rtf txt md xls xlsx ods ppt pptx odp csv cbz cbr nfo srt sub ass")
	return m
}()

// KindOf returns the category of a file name.
func KindOf(name string) Kind {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	return extKinds[ext]
}
