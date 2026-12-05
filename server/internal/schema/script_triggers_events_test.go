package schema_test

import (
	"testing"

	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/stretchr/testify/assert"
)

// The keystroke, size-change and panel triggers run now, set where FileMaker
// sets them, and in the modes the trigger review checks them against.
func TestKeystrokeSizeAndPanelTriggersRun(t *testing.T) {
	// OnObjectKeystroke is set on a field, in Browse and Find mode.
	assert.True(t, schema.TriggerEventRuns("OnObjectKeystroke", true))
	assert.False(t, schema.TriggerEventRuns("OnObjectKeystroke", false), "set on the layout, it is not a field's event")
	assert.True(t, schema.TriggerEventRunsInFind("OnObjectKeystroke"))

	// OnLayoutKeystroke is set on the layout, in Browse and Find mode.
	assert.True(t, schema.TriggerEventRuns("OnLayoutKeystroke", false))
	assert.True(t, schema.TriggerEventRunsInFind("OnLayoutKeystroke"))

	// OnLayoutSizeChange is set on the layout, in Browse mode.
	assert.True(t, schema.TriggerEventRuns("OnLayoutSizeChange", false))
	assert.False(t, schema.TriggerEventRunsInFind("OnLayoutSizeChange"))

	// OnPanelSwitch is set on a tab or slide control, in Browse mode.
	assert.True(t, schema.TriggerEventRuns("OnPanelSwitch", true))
	assert.False(t, schema.TriggerEventRuns("OnPanelSwitch", false), "set on the layout, it is not a control's event")
	assert.False(t, schema.TriggerEventRunsInFind("OnPanelSwitch"))

	// Events File4Base does not run are still not run.
	assert.False(t, schema.TriggerEventRuns("OnTabSwitch", true))
	assert.False(t, schema.TriggerEventRuns("OnTabSwitch", false))
}
