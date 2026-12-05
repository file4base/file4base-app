package dbal

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

// A line that the tool writes in pieces is dropped whole, and a line that
// only starts like a dropped one is kept.
func TestLineFilterDropsWholeLinesAcrossWrites(t *testing.T) {
	var out bytes.Buffer
	f := &lineFilter{next: &out, drop: []string{mariaSandboxLine}}
	// The tool pads the sandbox line with a blank (its output has "*/ ").
	for _, chunk := range []string{"/*M!999999\\- enable the sa", "ndbox mode */ \n-- keep\n/*M!999999\\- enable the sandbox mode */ extra\nlast"} {
		_, err := f.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, f.flush())
	require.Equal(t, "-- keep\n/*M!999999\\- enable the sandbox mode */ extra\nlast", out.String())
}
