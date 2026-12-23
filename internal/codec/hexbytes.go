package codec

import "encoding/hex"

// HexBytes 是一段变长字节。在 CBOR 里编码为字节串，在 JSON 里显示为十六进制。
type HexBytes []byte

// MarshalText 输出十六进制。
func (b HexBytes) MarshalText() ([]byte, error) {
	return []byte(hex.EncodeToString(b)), nil
}

// UnmarshalText 解析十六进制。
func (b *HexBytes) UnmarshalText(text []byte) error {
	out, err := hex.DecodeString(string(text))
	if err != nil {
		return err
	}
	*b = out
	return nil
}

// MarshalCBOR 明确编码为字节串，不依赖编码库对文本接口的默认处理。
func (b HexBytes) MarshalCBOR() ([]byte, error) {
	return encMode.Marshal([]byte(b))
}

// UnmarshalCBOR 只接受字节串。
func (b *HexBytes) UnmarshalCBOR(data []byte) error {
	var raw []byte
	if err := decMode.Unmarshal(data, &raw); err != nil {
		return err
	}
	*b = raw
	return nil
}
