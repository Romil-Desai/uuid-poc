package idgen

import (
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Generator abstracts the three ID strategies behind the same benchmark API.
type Generator interface {
	Next() (uuid.UUID, error)
	Name() string
}

// UUIDv4Generator produces fully random UUIDs.
type UUIDv4Generator struct{}

func (g *UUIDv4Generator) Next() (uuid.UUID, error) {
	return uuid.NewRandom()
}

func (g *UUIDv4Generator) Name() string {
	return "uuid_v4"
}

// UUIDv7Generator produces time-ordered UUIDv7 identifiers.
type UUIDv7Generator struct{}

func (g *UUIDv7Generator) Next() (uuid.UUID, error) {
	return uuid.NewV7()
}

func (g *UUIDv7Generator) Name() string {
	return "uuid_v7"
}

// MACTimestampGenerator builds a custom sortable 128-bit ID:
// 48 bits timestamp(ms) | 48 bits node id | 32 bits sequence.
type MACTimestampGenerator struct {
	mu     sync.Mutex
	nodeID uint64
	lastMS uint64
	seq    uint32
}

// NewMACTimestampGenerator validates the configured 48-bit node identifier.
func NewMACTimestampGenerator(nodeID uint64) (*MACTimestampGenerator, error) {
	if nodeID > 0xFFFFFFFFFFFF {
		return nil, fmt.Errorf("node id 0x%x exceeds 48 bits", nodeID)
	}
	return &MACTimestampGenerator{nodeID: nodeID}, nil
}

// Next keeps IDs monotonic within a process by advancing a sequence inside the
// current millisecond and waiting only if that sequence is exhausted.
func (g *MACTimestampGenerator) Next() (uuid.UUID, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	nowMS := uint64(time.Now().UTC().UnixMilli())
	if nowMS < g.lastMS {
		nowMS = g.lastMS
	}
	if nowMS == g.lastMS {
		if g.seq == ^uint32(0) {
			for nowMS <= g.lastMS {
				time.Sleep(time.Millisecond)
				nowMS = uint64(time.Now().UTC().UnixMilli())
			}
			g.seq = 0
			g.lastMS = nowMS
		} else {
			g.seq++
		}
	} else {
		g.seq = 0
		g.lastMS = nowMS
	}

	var raw [16]byte
	put48(raw[0:6], nowMS)
	put48(raw[6:12], g.nodeID)
	binary.BigEndian.PutUint32(raw[12:16], g.seq)

	return uuid.UUID(raw), nil
}

func (g *MACTimestampGenerator) Name() string {
	return "mac_ts"
}

// put48 encodes a 48-bit unsigned integer into 6 bytes in big-endian order so
// lexicographic comparison preserves the intended sort order.
func put48(dst []byte, value uint64) {
	dst[0] = byte(value >> 40)
	dst[1] = byte(value >> 32)
	dst[2] = byte(value >> 24)
	dst[3] = byte(value >> 16)
	dst[4] = byte(value >> 8)
	dst[5] = byte(value)
}
