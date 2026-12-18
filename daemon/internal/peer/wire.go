// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"encoding/binary"
	"fmt"
	"io"

	"google.golang.org/protobuf/proto"

	"git.drakia.xyz/Relvia/slop/daemon/proto"
)

// maxFrame bounds one control-stream message.
const maxFrame = 1 << 20

// writeFrame sends one length-prefixed Envelope.
func writeFrame(w io.Writer, env *pb.Envelope) error {
	body, err := proto.Marshal(env)
	if err != nil {
		return err
	}
	if len(body) > maxFrame {
		return fmt.Errorf("message too large (%d bytes)", len(body))
	}
	buf := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(buf, uint32(len(body)))
	copy(buf[4:], body)
	_, err = w.Write(buf)
	return err
}

// readFrame reads one length-prefixed Envelope.
func readFrame(r io.Reader) (*pb.Envelope, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > maxFrame {
		return nil, fmt.Errorf("message too large (%d bytes)", n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	env := &pb.Envelope{}
	if err := proto.Unmarshal(body, env); err != nil {
		return nil, fmt.Errorf("bad message: %w", err)
	}
	return env, nil
}
