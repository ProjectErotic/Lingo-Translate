package unity

// UnityFS container support: 2020+ Unity builds ship the whole asset database
// inside <game>_Data/data.unity3d — a UnityFS bundle whose payload blocks are
// LZ4/LZ4HC compressed. Walking the directory therefore finds no serialized
// objects at all (Files Scanned: 2, Entries: 0), which is why we decompress the
// bundle in-process and scan its blocks with the same length-prefixed string
// walker used for loose .assets files.
//
// ponytail: LZMA-compressed bundles (compression type 1) are rejected — no xz
// decoder in the dependency set and shipped adult-game builds use LZ4. Add a
// decoder only if a real game shows up with type 1.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lingo-translate/pkg/model"
)

const unityFSMagic = "UnityFS\x00"

// UnityFSBlock is one decompressed data block.
type UnityFSBlock []byte

// unityFSNode is one entry of the bundle's node (file) table.
type unityFSNode struct {
	offset int64
	size   int64
	path   string
}

// skipped reports whether the node holds no user-facing text: raw resource
// streams, engine settings and the built-in resources bundle.
func (n unityFSNode) skipped() bool {
	p := strings.ToLower(n.path)
	if strings.HasSuffix(p, ".ress") || strings.HasSuffix(p, ".resource") {
		return true
	}
	return strings.HasPrefix(p, "globalgamemanagers") || strings.Contains(p, "unity_builtin_extra")
}

// readUnityFSBlocks parses a UnityFS bundle and returns every decompressed
// data block in file order.
func readUnityFSBlocks(data []byte) ([]UnityFSBlock, error) {
	blocks, _, err := readUnityFSBundle(data)
	return blocks, err
}

// readUnityFSBundle parses a UnityFS bundle: every decompressed data block in
// file order plus the node (file) table.
func readUnityFSBundle(data []byte) ([]UnityFSBlock, []unityFSNode, error) {
	if len(data) < 8+4 || string(data[:8]) != unityFSMagic {
		return nil, nil, errors.New("not a UnityFS bundle")
	}
	pos := 8
	pos += 4 // header version
	_, pos = readUnityCStr(data, pos)
	_, pos = readUnityCStr(data, pos)
	if pos+8+12 > len(data) {
		return nil, nil, errors.New("truncated UnityFS header")
	}
	pos += 8 // total size
	compBlocksInfo := int(binary.BigEndian.Uint32(data[pos:]))
	uncompBlocksInfo := int(binary.BigEndian.Uint32(data[pos+4:]))
	flags := binary.BigEndian.Uint32(data[pos+8:])
	pos += 12

	compression := flags & 0x3f
	// UnityFS archive flags (AssetStudio): 0x80 = blocksInfo stored at the end
	// of the file, 0x200 = blocksInfo is 16-byte aligned after the header.
	blocksAtEnd := flags&0x80 != 0
	if flags&0x200 != 0 {
		pos = (pos + 15) &^ 15
	}

	infoStart := pos
	if blocksAtEnd {
		infoStart = len(data) - compBlocksInfo
	}
	if infoStart < 0 || compBlocksInfo < 0 || infoStart+compBlocksInfo > len(data) {
		return nil, nil, errors.New("UnityFS blocksInfo out of range")
	}
	info, err := decompressUnityBlock(compression, data[infoStart:infoStart+compBlocksInfo], uncompBlocksInfo)
	if err != nil {
		return nil, nil, fmt.Errorf("blocksInfo: %w", err)
	}
	if len(info) < 20 {
		return nil, nil, errors.New("UnityFS blocksInfo too short")
	}

	ip := 16 // md5 hash
	blockCount := int(binary.BigEndian.Uint32(info[ip:]))
	ip += 4
	if blockCount <= 0 || blockCount > 100000 {
		return nil, nil, fmt.Errorf("unreasonable UnityFS block count %d", blockCount)
	}
	type blockMeta struct {
		unc, comp int
		flags     uint16
	}
	blocks := make([]blockMeta, blockCount)
	for i := 0; i < blockCount; i++ {
		if ip+10 > len(info) {
			return nil, nil, errors.New("truncated UnityFS block table")
		}
		blocks[i] = blockMeta{
			unc:   int(binary.BigEndian.Uint32(info[ip:])),
			comp:  int(binary.BigEndian.Uint32(info[ip+4:])),
			flags: binary.BigEndian.Uint16(info[ip+8:]),
		}
		ip += 10
	}

	var nodes []unityFSNode
	if ip+4 <= len(info) {
		nodeCount := int(binary.BigEndian.Uint32(info[ip:]))
		ip += 4
		for i := 0; i < nodeCount && ip+20 <= len(info); i++ {
			n := unityFSNode{
				offset: int64(binary.BigEndian.Uint64(info[ip:])),
				size:   int64(binary.BigEndian.Uint64(info[ip+8:])),
			}
			ip += 20 // offset, size, flags
			end := ip
			for end < len(info) && info[end] != 0 {
				end++
			}
			n.path = string(info[ip:end])
			ip = end + 1
			nodes = append(nodes, n)
		}
	}

	dataStart := pos
	if !blocksAtEnd {
		dataStart = infoStart + compBlocksInfo
		// Block data is 16-byte aligned after the blocksInfo (verified on
		// Unity 2022.3 builds: info ends at 10139, block 0 starts at 10144).
		dataStart = (dataStart + 15) &^ 15
	}
	cur := dataStart
	out := make([]UnityFSBlock, 0, blockCount)
	for i, b := range blocks {
		if b.comp < 0 || cur+b.comp > len(data) {
			return out, nodes, fmt.Errorf("block %d runs past end of file", i)
		}
		bt := uint32(b.flags) & 0x3f
		if bt == 0 {
			bt = compression
		}
		raw, err := decompressUnityBlock(bt, data[cur:cur+b.comp], b.unc)
		if err != nil {
			return out, nodes, fmt.Errorf("block %d: %w", i, err)
		}
		out = append(out, raw)
		cur += b.comp
	}
	return out, nodes, nil
}

func readUnityCStr(data []byte, pos int) (string, int) {
	end := pos
	for end < len(data) && data[end] != 0 {
		end++
	}
	if end >= len(data) {
		return string(data[pos:]), len(data)
	}
	return string(data[pos:end]), end + 1
}

// decompressUnityBlock decodes one compressed chunk (container or block level).
// Compression ids follow the UnityFS spec: 0 none, 1 LZMA, 2 LZ4, 3 LZ4HC.
func decompressUnityBlock(compression uint32, src []byte, size int) ([]byte, error) {
	switch compression {
	case 0:
		if size <= 0 || size > len(src) {
			size = len(src)
		}
		return src[:size], nil
	case 2, 3:
		if size <= 0 || size > 1<<30 {
			return nil, fmt.Errorf("unreasonable LZ4 output size %d", size)
		}
		return lz4BlockDecode(src, size)
	case 1:
		return nil, errors.New("LZMA-compressed UnityFS is not supported")
	default:
		return nil, fmt.Errorf("unknown UnityFS compression %d", compression)
	}
}

// lz4BlockDecode decompresses a raw LZ4 block (no frame header) into dstSize
// bytes — the same algorithm as LZ4_decompress_safe.
func lz4BlockDecode(src []byte, dstSize int) ([]byte, error) {
	dst := make([]byte, dstSize)
	si, di := 0, 0
	for si < len(src) {
		token := int(src[si])
		si++
		litLen := token >> 4
		if litLen == 15 {
			for {
				if si >= len(src) {
					return nil, errors.New("lz4: truncated literal length")
				}
				b := int(src[si])
				si++
				litLen += b
				if b != 255 {
					break
				}
			}
		}
		if si+litLen > len(src) || di+litLen > len(dst) {
			return nil, errors.New("lz4: literal run out of range")
		}
		copy(dst[di:], src[si:si+litLen])
		di += litLen
		si += litLen
		if si >= len(src) {
			break // the last sequence ends with literals and no match
		}
		if si+2 > len(src) {
			return nil, errors.New("lz4: truncated match offset")
		}
		offset := int(src[si]) | int(src[si+1])<<8
		si += 2
		if offset == 0 || offset > di {
			return nil, fmt.Errorf("lz4: invalid match offset %d", offset)
		}
		matchLen := token & 0x0f
		if matchLen == 15 {
			for {
				if si >= len(src) {
					return nil, errors.New("lz4: truncated match length")
				}
				b := int(src[si])
				si++
				matchLen += b
				if b != 255 {
					break
				}
			}
		}
		matchLen += 4
		if di+matchLen > len(dst) {
			return nil, errors.New("lz4: match run out of range")
		}
		// Overlapping copies are legal: byte-by-byte is the reference behavior.
		for k := 0; k < matchLen; k++ {
			dst[di] = dst[di-offset]
			di++
		}
	}
	return dst[:di], nil
}

// extractUnityFSBundle scans every decompressed block of a data.unity3d bundle
// for length-prefixed strings, skipping nodes that hold no user text
// (globalgamemanagers, builtin resources, raw .resS streams). Returns the
// number of blocks scanned.
func (p *Parser) extractUnityFSBundle(ctx context.Context, dir, path string, entries *[]model.TextEntry, unique map[string]bool) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	blocks, nodes, err := readUnityFSBundle(data)
	if err != nil {
		return 0, err
	}
	relPath, _ := filepath.Rel(dir, path)
	now := time.Now()
	scanned := 0
	streamPos := 0
	for bi, blk := range blocks {
		blockStart := streamPos
		streamPos += len(blk)
		select {
		case <-ctx.Done():
			return scanned, ctx.Err()
		default:
		}
		scanned++
		scanSerializedStrings(blk, func(off int, s string) {
			abs := blockStart + off
			for _, n := range nodes {
				if n.skipped() && int64(abs) >= n.offset && int64(abs) < n.offset+n.size {
					return
				}
			}
			if !isTranslatable(s) {
				return
			}
			unique[s] = true
			*entries = append(*entries, model.TextEntry{
				ID:        fmt.Sprintf("%s:b%d:%x", relPath, bi, off),
				Source:    s,
				FilePath:  relPath,
				KeyPath:   fmt.Sprintf("b%d:%x", bi, off),
				Status:    model.StatusUntranslated,
				Context:   "Serialized string",
				UpdatedAt: now,
			})
		})
	}
	return scanned, nil
}

// findUnityFSBundle returns the path of <dir>/<*_Data>/data.unity3d when the
// game is a compressed-bundle build, or "" otherwise.
func findUnityFSBundle(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasSuffix(e.Name(), "_Data") {
			continue
		}
		p := filepath.Join(dir, e.Name(), "data.unity3d")
		if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
			return p
		}
	}
	return ""
}
