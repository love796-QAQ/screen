package main

import (
	"encoding/hex"
	"errors"
)

const tunnelBinaryHeaderSize = 33

func encodeTunnelBinary(streamID string, data []byte) ([]byte, error) {
	if len(streamID) != 32 {
		return nil, errors.New("invalid binary stream id")
	}
	if _, err := hex.DecodeString(streamID); err != nil {
		return nil, errors.New("invalid binary stream id")
	}
	frame := make([]byte, tunnelBinaryHeaderSize+len(data))
	frame[0] = 1
	copy(frame[1:tunnelBinaryHeaderSize], streamID)
	copy(frame[tunnelBinaryHeaderSize:], data)
	return frame, nil
}

func decodeTunnelBinary(frame []byte) (string, []byte, error) {
	if len(frame) < tunnelBinaryHeaderSize || frame[0] != 1 {
		return "", nil, errors.New("invalid binary tunnel frame")
	}
	id := string(frame[1:tunnelBinaryHeaderSize])
	if _, err := hex.DecodeString(id); err != nil {
		return "", nil, errors.New("invalid binary stream id")
	}
	return id, frame[tunnelBinaryHeaderSize:], nil
}
