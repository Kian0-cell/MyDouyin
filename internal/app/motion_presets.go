package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Unified Apple macOS / visionOS calibrated spring physics presets for XoDouyin.
// Every animation here runs on the GPU paint pass (AnimatePose / Transition /
// AnimateTo) and automatically honors the system ReduceMotion accessibility flag.
var (
	springModal = ui.Animation{
		Spring: ui.SpringOptions{Duration: 340 * time.Millisecond, Bounce: 0.12},
	}
	springPopover = ui.Animation{
		Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.18},
	}
	springOSD = ui.Animation{
		Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.16},
	}
	springPill = ui.Animation{
		Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0.22},
	}
	springCard = ui.Animation{
		Spring: ui.SpringOptions{Duration: 320 * time.Millisecond, Bounce: 0.14},
	}
	springKnob = ui.Animation{
		Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.24},
	}
	springTactile = ui.Animation{
		Spring: ui.SpringOptions{Duration: 210 * time.Millisecond, Bounce: 0.20},
	}
	springCurve = ui.Animation{
		Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0.10},
	}
)

var (
	// modalTransition gives large Liquid Glass dialogs (Settings, EQ Studio,
	// Watch History, Global Search) a crisp spring scale + upward glide entrance.
	modalTransition = ui.ElementTransition{
		Animation:    &springModal,
		Enter:        &ui.Motion{Opacity: 0, Scale: 0.955, Y: 14},
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.975, Y: 6},
		ExitDuration: 140 * time.Millisecond,
	}

	// popoverTransition gives control-bar menus, Sleep Timer, and Hot Search
	// popovers a snappy elastic spring pop.
	popoverTransition = ui.ElementTransition{
		Animation:    &springPopover,
		Enter:        &ui.Motion{Opacity: 0, Scale: 0.93, Y: 8},
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.96, Y: 4},
		ExitDuration: 120 * time.Millisecond,
	}

	// osdTransition drops centered Liquid Glass OSD capsules (Volume / Speed /
	// Sleep / A-B Loop) smoothly from the top with subtle spring bounce.
	osdTransition = ui.ElementTransition{
		Animation:    &springOSD,
		Enter:        &ui.Motion{Opacity: 0, Scale: 0.93, Y: -12},
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.96, Y: -6},
		ExitDuration: 150 * time.Millisecond,
	}

	// pillTransition gives floating interactive pills (Resume Banner, A-B Loop,
	// Clipboard Link Radar, Gravity Field Greeting/Footer) a lively spring entrance.
	pillTransition = ui.ElementTransition{
		Animation:    &springPill,
		Enter:        &ui.Motion{Opacity: 0, Scale: 0.92, Y: 8},
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.95, Y: 4},
		ExitDuration: 130 * time.Millisecond,
	}
)

// attachTactileSpring applies GPU-composited spring hover lift and tactile
// press micro-squash to interactive pills, preset chips, and cards.
func attachTactileSpring(el ui.Element, hoverScale, pressScale, hoverLift float32) ui.Element {
	pose := ui.Pose{Scale: 1}
	switch {
	case el.Pressed():
		pose = ui.Pose{Scale: pressScale, Y: 0.5}
	case el.Hovered():
		pose = ui.Pose{Scale: hoverScale, Y: -hoverLift}
	}
	return el.AnimatePose(pose, springTactile)
}

// staggerCardTransition returns an OriginKit / Transitions.dev calibrated
// staggered entrance transition for grid & timeline cards.
func staggerCardTransition(idx int) ui.ElementTransition {
	delay := time.Duration(min(idx, 8)) * 18 * time.Millisecond
	return ui.ElementTransition{
		Animation: &ui.Animation{
			Spring: ui.SpringOptions{Duration: 290 * time.Millisecond, Bounce: 0.14},
			Delay:  delay,
		},
		Enter:        &ui.Motion{Opacity: 0, Scale: 0.96, Y: 10},
		Exit:         &ui.Motion{Opacity: 0, Scale: 0.975},
		ExitDuration: 120 * time.Millisecond,
	}
}
