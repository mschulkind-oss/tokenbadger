//go:build !goccyjson

package local

import stdjson "encoding/json"

// jsonMarshal and jsonUnmarshal are the collector's JSON decode/encode seam
// (Spike B, docs/research/ingestion-efficiency.md). The default build uses
// stdlib encoding/json; the goccyjson build tag swaps the implementation
// without changing any call site or the json.RawMessage types in use.
//
// Error-type warning: the two backends do NOT return the same concrete
// error types. goccy/go-json returns its own *errors.SyntaxError /
// *errors.UnmarshalTypeError (with messages identical to stdlib's), while
// this build returns encoding/json's types. Callers in internal/local must
// therefore compare errors only by err != nil or by message, and must never
// use errors.As / type assertions against stdlib json error types on errors
// coming from this seam.
func jsonMarshal(v any) ([]byte, error)      { return stdjson.Marshal(v) }
func jsonUnmarshal(data []byte, v any) error { return stdjson.Unmarshal(data, v) }
