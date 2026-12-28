// Package livedebugger holds the protobuf types of the Live Debugger protocol,
// used to decode snapshot data.
//
// The types are registered under the proto package dtctl.sdk.livedebugger, with
// file paths under dtctl/sdk/livedebugger/, not under the protocol's own
// com.rookout package. Other copies of the protocol register com.rookout
// (dtctl v0.49.0 and older do, from pkg/proto/livedebugger), and protobuf
// panics at startup when two packages register the same names. Message names
// do not appear on the wire, so the encoding is unchanged. Keep these names
// when regenerating the files.
package livedebugger
