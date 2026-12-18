package lifecycle

import (
	"errors"
	"fmt"
	"testing"
)

func liveState(release ReleaseID) State {
	return State{
		ServiceID:     "svc_1",
		Service:       ServiceLive,
		ActiveRelease: release,
		Replicas:      2,
		Healthy:       true,
	}
}

func advanceTo(t *testing.T, state State, stages []Stage) (State, []Effect) {
	t.Helper()
	var all []Effect
	for _, stage := range stages {
		opID := OperationID("")
		if state.Operation != nil {
			opID = state.Operation.ID
		}
		next, effects, err := Transition(state, Event{Kind: EventStage, OperationID: opID, Stage: stage})
		if err != nil {
			t.Fatalf("advance to %s: %v", stage, err)
		}
		state = next
		all = append(all, effects...)
	}
	return state, all
}

func stageSequence(action OperationKind, through Stage) []Stage {
	plan, ok := stagePlan(action)
	if !ok {
		return nil
	}
	var out []Stage
	for _, stage := range plan[1:] {
		out = append(out, stage)
		if stage == through {
			break
		}
	}
	return out
}

func hasEffect(effects []Effect, kind EffectKind) bool {
	for _, effect := range effects {
		if effect.Kind == kind {
			return true
		}
	}
	return false
}

func TestProjectServiceStatus(t *testing.T) {
	cases := []struct {
		name  string
		state State
		want  ServiceStatus
	}{
		{name: "deleted", state: State{Deleted: true}, want: ServiceDestroying},
		{name: "deploying", state: State{Operation: &Operation{Action: OperationDeploy, Status: OperationPending}}, want: ServiceDeploying},
		{name: "rolling back", state: State{Operation: &Operation{Action: OperationRollback, Status: OperationRunning}}, want: ServiceRollingBack},
		{name: "restarting", state: State{Operation: &Operation{Action: OperationConfigChange, Status: OperationRunning}}, want: ServiceRestarting},
		{name: "destroying", state: State{Operation: &Operation{Action: OperationDestroy, Status: OperationRunning}}, want: ServiceDestroying},
		{name: "failed operation", state: State{ActiveRelease: "rel_1", Healthy: true, Operation: &Operation{Action: OperationDeploy, Status: OperationFailed}}, want: ServiceFailed},
		{name: "cancelled with active release", state: State{ActiveRelease: "rel_1", Healthy: true, Operation: &Operation{Action: OperationDeploy, Status: OperationCancelled}}, want: ServiceLive},
		{name: "cancelled without active release", state: State{Operation: &Operation{Action: OperationDeploy, Status: OperationCancelled}}, want: ServiceFailed},
		{name: "succeeded live", state: State{ActiveRelease: "rel_1", Healthy: true, Operation: &Operation{Action: OperationDeploy, Status: OperationSucceeded}}, want: ServiceLive},
		{name: "succeeded degraded", state: State{ActiveRelease: "rel_1", Operation: &Operation{Action: OperationDeploy, Status: OperationSucceeded}}, want: ServiceDegraded},
		{name: "succeeded destroy", state: State{Deleted: true, Operation: &Operation{Action: OperationDestroy, Status: OperationSucceeded}}, want: ServiceDestroying},
		{name: "live", state: State{ActiveRelease: "rel_1", Healthy: true}, want: ServiceLive},
		{name: "degraded", state: State{ActiveRelease: "rel_1"}, want: ServiceDegraded},
		{name: "failed without release", state: State{LastFailure: FailureBuild}, want: ServiceFailed},
		{name: "persisted status fallback", state: State{Service: ServiceDeploying}, want: ServiceDeploying},
		{name: "empty default", state: State{}, want: ServiceFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ProjectServiceStatus(tc.state); got != tc.want {
				t.Fatalf("ProjectServiceStatus() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCommitPoints(t *testing.T) {
	cases := []struct {
		action OperationKind
		stage  Stage
		ok     bool
	}{
		{action: OperationDeploy, stage: StageRouteSwap, ok: true},
		{action: OperationBuild, stage: StageRouteSwap, ok: true},
		{action: OperationRollback, stage: StageRouteSwap, ok: true},
		{action: OperationConfigChange, stage: StageBackendCommit, ok: true},
		{action: OperationRestart, stage: StageBackendCommit, ok: true},
		{action: OperationScale, stage: StageBackendCommit, ok: true},
		{action: OperationDestroy, stage: StageDestroy, ok: true},
		{action: OperationCancel},
		{action: OperationRetry},
	}
	for _, tc := range cases {
		t.Run(string(tc.action), func(t *testing.T) {
			stage, ok := CommitPoint(tc.action)
			if ok != tc.ok || stage != tc.stage {
				t.Fatalf("CommitPoint(%q) = %q, %v; want %q, %v", tc.action, stage, ok, tc.stage, tc.ok)
			}
		})
	}
}

func TestLegalOperationFlows(t *testing.T) {
	cases := []struct {
		name        string
		event       Event
		action      OperationKind
		wantService ServiceStatus
		release     ReleaseID
		replicas    int
		effects     []EffectKind
		committed   bool
		endDeleted  bool
	}{
		{
			name:        "deploy",
			event:       Event{Kind: EventDeploy, Release: "rel_new", Replicas: 3},
			action:      OperationDeploy,
			wantService: ServiceDeploying,
			release:     "rel_new",
			replicas:    3,
			effects:     []EffectKind{EffectBuild, EffectStartContainers, EffectHealthCheck, EffectSwapRoutes, EffectDrainOld, EffectCleanup, EffectCompleted},
			committed:   true,
		},
		{
			name:        "build",
			event:       Event{Kind: EventBuild, Release: "rel_new", Replicas: 2},
			action:      OperationBuild,
			wantService: ServiceDeploying,
			release:     "rel_new",
			replicas:    2,
			effects:     []EffectKind{EffectBuild, EffectStartContainers, EffectHealthCheck, EffectSwapRoutes, EffectDrainOld, EffectCleanup, EffectCompleted},
			committed:   true,
		},
		{
			name:        "config change",
			event:       Event{Kind: EventConfigChange, Release: "rel_new", Replicas: 2},
			action:      OperationConfigChange,
			wantService: ServiceRestarting,
			release:     "rel_new",
			replicas:    2,
			effects:     []EffectKind{EffectStartContainers, EffectHealthCheck, EffectCommitBackend, EffectDrainOld, EffectCleanup, EffectCompleted},
			committed:   true,
		},
		{
			name:        "restart",
			event:       Event{Kind: EventRestart, Release: "rel_new", Replicas: 2},
			action:      OperationRestart,
			wantService: ServiceRestarting,
			release:     "rel_new",
			replicas:    2,
			effects:     []EffectKind{EffectStartContainers, EffectHealthCheck, EffectCommitBackend, EffectDrainOld, EffectCleanup, EffectCompleted},
			committed:   true,
		},
		{
			name:        "scale",
			event:       Event{Kind: EventScale, Release: "rel_new", Replicas: 4},
			action:      OperationScale,
			wantService: ServiceDeploying,
			release:     "rel_new",
			replicas:    4,
			effects:     []EffectKind{EffectCommitBackend, EffectCleanup, EffectCompleted},
			committed:   true,
		},
		{
			name:        "rollback",
			event:       Event{Kind: EventRollback, Release: "rel_old", Replicas: 2},
			action:      OperationRollback,
			wantService: ServiceRollingBack,
			release:     "rel_old",
			replicas:    2,
			effects:     []EffectKind{EffectStartContainers, EffectHealthCheck, EffectSwapRoutes, EffectDrainOld, EffectCleanup, EffectCompleted},
			committed:   true,
		},
		{
			name:        "destroy",
			event:       Event{Kind: EventDestroy, PurgeData: true},
			action:      OperationDestroy,
			wantService: ServiceDestroying,
			release:     "rel_old",
			replicas:    2,
			effects:     []EffectKind{EffectDestroy, EffectCleanup, EffectCompleted},
			committed:   true,
			endDeleted:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := liveState("rel_old")
			tc.event.OperationID = OperationID("op_" + string(tc.action))
			next, effects, err := Transition(start, tc.event)
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			if next.Operation == nil || next.Operation.Action != tc.action || next.Operation.Status != OperationPending || next.Operation.Progress.Stage != StageQueued {
				t.Fatalf("started operation = %+v", next.Operation)
			}
			if next.Service != tc.wantService {
				t.Fatalf("started service = %q, want %q", next.Service, tc.wantService)
			}
			if !hasEffect(effects, EffectQueued) {
				t.Fatalf("start effects = %v, missing queued", effects)
			}
			plan, _ := stagePlan(tc.action)
			point, _ := CommitPoint(tc.action)
			pointIndex, _ := stageIndex(plan, point)
			var stageEffects []Effect
			for i, stage := range plan[1:] {
				next, effects, err = Transition(next, Event{Kind: EventStage, OperationID: next.Operation.ID, Stage: stage})
				if err != nil {
					t.Fatalf("stage %s: %v", stage, err)
				}
				stageEffects = append(stageEffects, effects...)
				if next.Operation.Status != OperationRunning {
					t.Fatalf("status at %s = %q", stage, next.Operation.Status)
				}
				if next.Service != tc.wantService {
					t.Fatalf("service at %s = %q, want %q", stage, next.Service, tc.wantService)
				}
				wantCommitted := tc.committed && i+1 >= pointIndex
				if got := Committed(*next.Operation); got != wantCommitted {
					t.Fatalf("Committed at %s = %v, want %v", stage, got, wantCommitted)
				}
				if len(effects) != 1 {
					t.Fatalf("stage effects at %s = %v", stage, effects)
				}
			}
			next, finishEffects, err := Transition(next, Event{Kind: EventSucceed, OperationID: next.Operation.ID})
			if err != nil {
				t.Fatalf("succeed: %v", err)
			}
			stageEffects = append(stageEffects, finishEffects...)
			if next.Operation.Status != OperationSucceeded || len(finishEffects) != 1 || finishEffects[0].Kind != EffectCompleted {
				t.Fatalf("finished operation = %+v effects=%v", next.Operation, finishEffects)
			}
			for i, want := range tc.effects {
				if i >= len(stageEffects) || stageEffects[i].Kind != want {
					t.Fatalf("effect %d = %v, want %q", i, stageEffects, want)
				}
			}
			if len(stageEffects) != len(tc.effects) {
				t.Fatalf("effects = %v, want %v", stageEffects, tc.effects)
			}
			if tc.endDeleted {
				if !next.Deleted || next.Service != ServiceDestroying || next.ActiveRelease != "" || next.Replicas != 0 {
					t.Fatalf("destroyed state = %+v", next)
				}
				return
			}
			if next.ActiveRelease != tc.release || next.Replicas != tc.replicas || next.Service != ServiceLive || !next.Healthy {
				t.Fatalf("final state = %+v", next)
			}
			if next.Operation.TargetRelease != tc.event.Release && tc.event.Release != "" {
				t.Fatalf("target release = %q, want %q", next.Operation.TargetRelease, tc.event.Release)
			}
		})
	}
}

func TestDestroyPurgeEffect(t *testing.T) {
	state, _, err := Transition(liveState("rel_old"), Event{Kind: EventDestroy, OperationID: "op_destroy", PurgeData: true})
	if err != nil {
		t.Fatalf("destroy start: %v", err)
	}
	state, effects, err := Transition(state, Event{Kind: EventStage, OperationID: "op_destroy", Stage: StageDestroy})
	if err != nil {
		t.Fatalf("destroy stage: %v", err)
	}
	if len(effects) != 1 || effects[0].Kind != EffectDestroy || !effects[0].PurgeData {
		t.Fatalf("destroy effects = %v", effects)
	}
	if state.ActiveRelease != "rel_old" || state.Service != ServiceDestroying {
		t.Fatalf("state before completion = %+v", state)
	}
}

func TestCancellationBeforeCommit(t *testing.T) {
	cases := []struct {
		name   string
		event  Event
		action OperationKind
		to     Stage
	}{
		{name: "deploy queued", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy},
		{name: "deploy build", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, to: StageBuild},
		{name: "deploy startup", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, to: StageStartup},
		{name: "deploy health gate", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, to: StageHealthGate},
		{name: "build", event: Event{Kind: EventBuild, Release: "rel_new"}, action: OperationBuild, to: StageBuild},
		{name: "rollback startup", event: Event{Kind: EventRollback, Release: "rel_old"}, action: OperationRollback, to: StageStartup},
		{name: "rollback health gate", event: Event{Kind: EventRollback, Release: "rel_old"}, action: OperationRollback, to: StageHealthGate},
		{name: "config startup", event: Event{Kind: EventConfigChange, Release: "rel_new"}, action: OperationConfigChange, to: StageStartup},
		{name: "config health gate", event: Event{Kind: EventConfigChange, Release: "rel_new"}, action: OperationConfigChange, to: StageHealthGate},
		{name: "restart startup", event: Event{Kind: EventRestart, Release: "rel_new"}, action: OperationRestart, to: StageStartup},
		{name: "scale queued", event: Event{Kind: EventScale, Release: "rel_new", Replicas: 3}, action: OperationScale},
		{name: "destroy queued", event: Event{Kind: EventDestroy}, action: OperationDestroy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.event.OperationID = "op_cancel"
			state, _, err := Transition(liveState("rel_old"), tc.event)
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			if tc.to != "" {
				state, _ = advanceTo(t, state, stageSequence(tc.action, tc.to))
			}
			if Committed(*state.Operation) {
				t.Fatalf("operation unexpectedly committed at %s", state.Operation.Progress.Stage)
			}
			next, effects, err := Transition(state, Event{Kind: EventCancel, OperationID: state.Operation.ID})
			if err != nil {
				t.Fatalf("cancel: %v", err)
			}
			if next.Operation.Status != OperationCancelled || next.Operation.Failure != FailureCancelled {
				t.Fatalf("cancelled operation = %+v", next.Operation)
			}
			if next.ActiveRelease != "rel_old" || !next.Healthy || next.Service != ServiceLive || next.CandidateRelease != "" {
				t.Fatalf("cancelled state = %+v", next)
			}
			if !hasEffect(effects, EffectCleanupPartial) {
				t.Fatalf("cancel effects = %v", effects)
			}
		})
	}
}

func TestCancellationBeforeFirstCommitLeavesNoActiveRelease(t *testing.T) {
	state := State{ServiceID: "svc_1", Replicas: 1}
	state, _, err := Transition(state, Event{Kind: EventDeploy, OperationID: "op_deploy", Release: "rel_new"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	state, _, err = Transition(state, Event{Kind: EventStage, OperationID: "op_deploy", Stage: StageBuild})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	next, effects, err := Transition(state, Event{Kind: EventCancel, OperationID: "op_deploy"})
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if next.ActiveRelease != "" || next.CandidateRelease != "" || next.Service != ServiceFailed {
		t.Fatalf("cancelled first deploy = %+v", next)
	}
	if !hasEffect(effects, EffectCleanupPartial) {
		t.Fatalf("cancel effects = %v", effects)
	}
}

func TestCancellationAfterCommitRejected(t *testing.T) {
	cases := []struct {
		name   string
		event  Event
		action OperationKind
		to     Stage
	}{
		{name: "deploy route swap", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, to: StageRouteSwap},
		{name: "deploy drain", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, to: StageDrain},
		{name: "deploy cleanup", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, to: StageCleanup},
		{name: "build route swap", event: Event{Kind: EventBuild, Release: "rel_new"}, action: OperationBuild, to: StageRouteSwap},
		{name: "rollback route swap", event: Event{Kind: EventRollback, Release: "rel_old"}, action: OperationRollback, to: StageRouteSwap},
		{name: "config backend commit", event: Event{Kind: EventConfigChange, Release: "rel_new"}, action: OperationConfigChange, to: StageBackendCommit},
		{name: "restart backend commit", event: Event{Kind: EventRestart, Release: "rel_new"}, action: OperationRestart, to: StageBackendCommit},
		{name: "scale backend commit", event: Event{Kind: EventScale, Release: "rel_new", Replicas: 3}, action: OperationScale, to: StageBackendCommit},
		{name: "destroy effects begin", event: Event{Kind: EventDestroy}, action: OperationDestroy, to: StageDestroy},
		{name: "destroy cleanup", event: Event{Kind: EventDestroy}, action: OperationDestroy, to: StageCleanup},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.event.OperationID = "op_cancel"
			state, _, err := Transition(liveState("rel_old"), tc.event)
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			state, _ = advanceTo(t, state, stageSequence(tc.action, tc.to))
			if !Committed(*state.Operation) {
				t.Fatalf("operation should be committed at %s", state.Operation.Progress.Stage)
			}
			next, effects, err := Transition(state, Event{Kind: EventCancel, OperationID: state.Operation.ID})
			if !errors.Is(err, ErrCancellationRejected) || !errors.Is(err, ErrConflict) {
				t.Fatalf("cancel error = %v, want cancellation rejected conflict", err)
			}
			if len(effects) != 0 || next.Operation.Status != OperationRunning {
				t.Fatalf("rejected cancel changed state=%+v effects=%v", next, effects)
			}
			var typed *TransitionError
			if !errors.As(err, &typed) || typed.Code != ErrorCancellationRejected {
				t.Fatalf("typed error = %#v", err)
			}
			if next.Operation.Progress.Stage != tc.to {
				t.Fatalf("stage changed to %s", next.Operation.Progress.Stage)
			}
		})
	}
}

func TestFailureAndRetry(t *testing.T) {
	cases := []struct {
		name       string
		event      Event
		action     OperationKind
		to         Stage
		failure    FailureReason
		wantReason FailureReason
		committed  bool
		release    ReleaseID
	}{
		{
			name:       "deploy build failure default reason",
			event:      Event{Kind: EventDeploy, Release: "rel_new"},
			action:     OperationDeploy,
			to:         StageBuild,
			wantReason: FailureBuild,
			release:    "rel_old",
		},
		{
			name:       "deploy health gate explicit reason",
			event:      Event{Kind: EventDeploy, Release: "rel_new"},
			action:     OperationDeploy,
			to:         StageHealthGate,
			failure:    FailureHealthGate,
			wantReason: FailureHealthGate,
			release:    "rel_old",
		},
		{
			name:       "deploy route swap failure",
			event:      Event{Kind: EventDeploy, Release: "rel_new"},
			action:     OperationDeploy,
			to:         StageRouteSwap,
			failure:    FailureRouteSwap,
			wantReason: FailureRouteSwap,
			committed:  true,
			release:    "rel_old",
		},
		{
			name:       "config backend commit failure",
			event:      Event{Kind: EventConfigChange, Release: "rel_new"},
			action:     OperationConfigChange,
			to:         StageBackendCommit,
			failure:    FailureBackend,
			wantReason: FailureBackend,
			committed:  true,
			release:    "rel_old",
		},
		{
			name:       "config drain failure",
			event:      Event{Kind: EventConfigChange, Release: "rel_new"},
			action:     OperationConfigChange,
			to:         StageDrain,
			failure:    FailureBackend,
			wantReason: FailureBackend,
			committed:  true,
			release:    "rel_old",
		},
		{
			name:       "restart startup failure",
			event:      Event{Kind: EventRestart, Release: "rel_new"},
			action:     OperationRestart,
			to:         StageStartup,
			wantReason: FailureStartup,
			release:    "rel_old",
		},
		{
			name:       "scale failure",
			event:      Event{Kind: EventScale, Release: "rel_new", Replicas: 3},
			action:     OperationScale,
			to:         StageBackendCommit,
			failure:    FailureBackend,
			wantReason: FailureBackend,
			committed:  true,
			release:    "rel_old",
		},
		{
			name:       "rollback failure",
			event:      Event{Kind: EventRollback, Release: "rel_old"},
			action:     OperationRollback,
			to:         StageHealthGate,
			wantReason: FailureHealthGate,
			release:    "rel_old",
		},
		{
			name:       "destroy failure",
			event:      Event{Kind: EventDestroy, PurgeData: true},
			action:     OperationDestroy,
			to:         StageDestroy,
			failure:    FailureDestroy,
			wantReason: FailureDestroy,
			committed:  true,
			release:    "rel_old",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.event.OperationID = "op_fail"
			state, _, err := Transition(liveState("rel_old"), tc.event)
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			state, _ = advanceTo(t, state, stageSequence(tc.action, tc.to))
			next, effects, err := Transition(state, Event{Kind: EventFail, OperationID: state.Operation.ID, Failure: tc.failure, Message: "boom"})
			if err != nil {
				t.Fatalf("fail: %v", err)
			}
			if next.Operation.Status != OperationFailed || next.Operation.Failure != tc.wantReason {
				t.Fatalf("failed operation = %+v", next.Operation)
			}
			if next.LastFailure != tc.wantReason || next.Service != ServiceFailed {
				t.Fatalf("failed state = %+v", next)
			}
			if next.ActiveRelease != tc.release || next.Deleted {
				t.Fatalf("release after failure = %q deleted=%v, want %q", next.ActiveRelease, next.Deleted, tc.release)
			}
			if Committed(*next.Operation) != tc.committed {
				t.Fatalf("committed = %v, want %v", Committed(*next.Operation), tc.committed)
			}
			if !hasEffect(effects, EffectCleanupPartial) {
				t.Fatalf("failure effects = %v", effects)
			}
			retried, retryEffects, err := Transition(next, Event{Kind: EventRetry, OperationID: "op_retry"})
			if err != nil {
				t.Fatalf("retry: %v", err)
			}
			if retried.Operation == nil || retried.Operation.ID != "op_retry" || retried.Operation.Action != tc.action || retried.Operation.Status != OperationPending {
				t.Fatalf("retried operation = %+v", retried.Operation)
			}
			if retried.Operation.Progress.Stage != StageQueued || retried.Operation.TargetRelease != next.Operation.TargetRelease {
				t.Fatalf("retried stage/target = %+v", retried.Operation)
			}
			if retried.Operation.PurgeData != next.Operation.PurgeData || retried.LastFailure != "" {
				t.Fatalf("retry lost purge/data or last failure = %+v", retried)
			}
			if !hasEffect(retryEffects, EffectQueued) {
				t.Fatalf("retry effects = %v", retryEffects)
			}
			nextRetrySuccess, _, err := Transition(retried, Event{Kind: EventStage, OperationID: "op_retry", Stage: stageSequence(tc.action, tc.to)[0]})
			if err != nil {
				t.Fatalf("retry first stage: %v", err)
			}
			if nextRetrySuccess.Operation.Status != OperationRunning {
				t.Fatalf("retried operation did not run: %+v", nextRetrySuccess.Operation)
			}
		})
	}
}

func TestDeleteThenRetryRejected(t *testing.T) {
	state, _, err := Transition(liveState("rel_old"), Event{Kind: EventDestroy, OperationID: "op_destroy"})
	if err != nil {
		t.Fatalf("start destroy: %v", err)
	}
	state, _ = advanceTo(t, state, []Stage{StageDestroy, StageCleanup})
	state, _, err = Transition(state, Event{Kind: EventSucceed, OperationID: "op_destroy"})
	if err != nil {
		t.Fatalf("succeed destroy: %v", err)
	}
	for _, event := range []Event{
		{Kind: EventDeploy, OperationID: "op_new_deploy", Release: "rel_new"},
		{Kind: EventBuild, OperationID: "op_new_build", Release: "rel_new"},
		{Kind: EventConfigChange, OperationID: "op_new_config", Release: "rel_new"},
		{Kind: EventRestart, OperationID: "op_new_restart", Release: "rel_new"},
		{Kind: EventScale, OperationID: "op_new_scale", Release: "rel_new", Replicas: 2},
		{Kind: EventRollback, OperationID: "op_new_rollback", Release: "rel_old"},
		{Kind: EventDestroy, OperationID: "op_new_destroy"},
		{Kind: EventRetry, OperationID: "op_new_retry"},
		{Kind: EventHealthy},
		{Kind: EventUnhealthy},
	} {
		next, effects, err := Transition(state, event)
		if !errors.Is(err, ErrServiceDestroyed) {
			t.Fatalf("event %s error = %v, want service destroyed", event.Kind, err)
		}
		if len(effects) != 0 || next.Deleted != true {
			t.Fatalf("event %s changed deleted state=%+v effects=%v", event.Kind, next, effects)
		}
	}
}

func TestRecoverInterrupted(t *testing.T) {
	cases := []struct {
		name      string
		event     Event
		action    OperationKind
		to        Stage
		committed bool
		active    ReleaseID
	}{
		{name: "pending deploy", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, active: "rel_old"},
		{name: "running deploy before commit", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, to: StageHealthGate, active: "rel_old"},
		{name: "running deploy after commit", event: Event{Kind: EventDeploy, Release: "rel_new"}, action: OperationDeploy, to: StageDrain, committed: true, active: "rel_new"},
		{name: "pending config", event: Event{Kind: EventConfigChange, Release: "rel_new"}, action: OperationConfigChange, active: "rel_old"},
		{name: "running config before commit", event: Event{Kind: EventConfigChange, Release: "rel_new"}, action: OperationConfigChange, to: StageHealthGate, active: "rel_old"},
		{name: "running config after commit", event: Event{Kind: EventConfigChange, Release: "rel_new"}, action: OperationConfigChange, to: StageBackendCommit, committed: true, active: "rel_new"},
		{name: "running rollback before commit", event: Event{Kind: EventRollback, Release: "rel_old"}, action: OperationRollback, to: StageHealthGate, active: "rel_old"},
		{name: "pending scale", event: Event{Kind: EventScale, Release: "rel_new", Replicas: 3}, action: OperationScale, active: "rel_old"},
		{name: "running destroy", event: Event{Kind: EventDestroy}, action: OperationDestroy, to: StageDestroy, committed: true, active: "rel_old"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.event.OperationID = "op_recover"
			state, _, err := Transition(liveState("rel_old"), tc.event)
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			if tc.to != "" {
				state, _ = advanceTo(t, state, stageSequence(tc.action, tc.to))
			}
			next, effects, err := Transition(state, Event{Kind: EventRecover, OperationID: state.Operation.ID})
			if err != nil {
				t.Fatalf("recover: %v", err)
			}
			if next.Operation.Status != OperationFailed || next.Operation.Failure != FailureInterrupted {
				t.Fatalf("recovered operation = %+v", next.Operation)
			}
			if next.Operation.Message != "interrupted by control plane restart" {
				t.Fatalf("recovered message = %q", next.Operation.Message)
			}
			if next.LastFailure != FailureInterrupted || next.Service != ServiceFailed || next.Deleted {
				t.Fatalf("recovered state = %+v", next)
			}
			if next.ActiveRelease != tc.active {
				t.Fatalf("active release = %q, want %q", next.ActiveRelease, tc.active)
			}
			if Committed(*next.Operation) != tc.committed {
				t.Fatalf("committed = %v, want %v", Committed(*next.Operation), tc.committed)
			}
			if !hasEffect(effects, EffectCleanupPartial) || !hasEffect(effects, EffectReconcileActive) {
				t.Fatalf("recovery effects = %v", effects)
			}
		})
	}
}

func TestRecoveryLeavesUncommittedReleaseInactive(t *testing.T) {
	state := State{ServiceID: "svc_1", Replicas: 1}
	state, _, err := Transition(state, Event{Kind: EventDeploy, OperationID: "op_deploy", Release: "rel_new"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	state, _ = advanceTo(t, state, []Stage{StageBuild, StageStartup, StageHealthGate})
	next, effects, err := Transition(state, Event{Kind: EventRecover, OperationID: "op_deploy"})
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if next.ActiveRelease != "" || next.CandidateRelease != "rel_new" {
		t.Fatalf("uncommitted release became active: %+v", next)
	}
	if hasEffect(effects, EffectReconcileActive) || !hasEffect(effects, EffectCleanupPartial) {
		t.Fatalf("recovery effects = %v", effects)
	}
}

func TestRecoveryRejectsIdleAndNoOpForTerminal(t *testing.T) {
	state := liveState("rel_old")
	for _, event := range []Event{
		{Kind: EventRecover},
		{Kind: EventRecover, OperationID: "op_stale"},
		{Kind: EventRecover, OperationID: " "},
	} {
		assertStaleOperation(t, state, event)
	}
	var err error
	state, _, err = Transition(state, Event{Kind: EventRestart, OperationID: "op_restart", Release: "rel_new"})
	if err != nil {
		t.Fatalf("start restart: %v", err)
	}
	state, _ = advanceTo(t, state, []Stage{StageStartup, StageHealthGate, StageBackendCommit, StageDrain, StageCleanup})
	state, _, err = Transition(state, Event{Kind: EventSucceed, OperationID: "op_restart"})
	if err != nil {
		t.Fatalf("succeed: %v", err)
	}
	next, effects, err := Transition(state, Event{Kind: EventRecover, OperationID: "op_restart"})
	if err != nil {
		t.Fatalf("terminal recover: %v", err)
	}
	if len(effects) != 0 || next.Operation.Status != OperationSucceeded {
		t.Fatalf("terminal recover = %+v effects=%v", next, effects)
	}
}

func TestHealthTransitions(t *testing.T) {
	state := liveState("rel_old")
	degraded, effects, err := Transition(state, Event{Kind: EventUnhealthy})
	if err != nil {
		t.Fatalf("unhealthy: %v", err)
	}
	if degraded.Healthy || degraded.Service != ServiceDegraded || len(effects) != 0 {
		t.Fatalf("degraded = %+v effects=%v", degraded, effects)
	}
	live, effects, err := Transition(degraded, Event{Kind: EventHealthy})
	if err != nil {
		t.Fatalf("healthy: %v", err)
	}
	if !live.Healthy || live.Service != ServiceLive || len(effects) != 0 {
		t.Fatalf("live = %+v effects=%v", live, effects)
	}
}

func TestIllegalTransitions(t *testing.T) {
	activeDeploy, _, err := Transition(liveState("rel_old"), Event{Kind: EventDeploy, OperationID: "op_active", Release: "rel_new"})
	if err != nil {
		t.Fatalf("seed active deploy: %v", err)
	}
	afterCommit, _ := advanceTo(t, activeDeploy, []Stage{StageBuild, StageStartup, StageHealthGate, StageRouteSwap})
	failedOp := liveState("rel_old")
	failedOp.Operation = &Operation{ID: "op_fail", Action: OperationDeploy, Status: OperationFailed, Progress: Progress{Stage: StageBuild}}
	succeededOp := liveState("rel_old")
	succeededOp.Operation = &Operation{ID: "op_done", Action: OperationDeploy, Status: OperationSucceeded, Progress: Progress{Stage: StageCleanup}}
	cases := []struct {
		name     string
		state    State
		event    Event
		sentinel error
		code     ErrorCode
	}{
		{name: "unknown event", state: liveState("rel_old"), event: Event{}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "start while active", state: activeDeploy, event: Event{Kind: EventRestart, OperationID: "op_new", Release: "rel_x"}, sentinel: ErrOperationInProgress, code: ErrorOperationInProgress},
		{name: "scale zero", state: liveState("rel_old"), event: Event{Kind: EventScale, OperationID: "op_scale", Replicas: 0}, sentinel: ErrInvalidScale, code: ErrorInvalidScale},
		{name: "config without active release", state: State{ServiceID: "svc_1", Replicas: 1}, event: Event{Kind: EventConfigChange, OperationID: "op_config", Release: "rel_new"}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "restart without active release", state: State{ServiceID: "svc_1", Replicas: 1}, event: Event{Kind: EventRestart, OperationID: "op_restart", Release: "rel_new"}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "scale without active release", state: State{ServiceID: "svc_1", Replicas: 1}, event: Event{Kind: EventScale, OperationID: "op_scale", Release: "rel_new", Replicas: 2}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "deploy zero replicas", state: State{ServiceID: "svc_1"}, event: Event{Kind: EventDeploy, OperationID: "op_deploy", Release: "rel_new"}, sentinel: ErrInvalidScale, code: ErrorInvalidScale},
		{name: "build zero replicas", state: State{ServiceID: "svc_1"}, event: Event{Kind: EventBuild, OperationID: "op_build", Release: "rel_new"}, sentinel: ErrInvalidScale, code: ErrorInvalidScale},
		{name: "rollback zero replicas", state: State{ServiceID: "svc_1"}, event: Event{Kind: EventRollback, OperationID: "op_rollback", Release: "rel_old"}, sentinel: ErrInvalidScale, code: ErrorInvalidScale},
		{name: "scale negative", state: liveState("rel_old"), event: Event{Kind: EventScale, OperationID: "op_scale", Replicas: -1}, sentinel: ErrInvalidScale, code: ErrorInvalidScale},
		{name: "rollback without target", state: liveState("rel_old"), event: Event{Kind: EventRollback, OperationID: "op_rollback"}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "stage without operation", state: liveState("rel_old"), event: Event{Kind: EventStage, OperationID: "op_none", Stage: StageBuild}, sentinel: ErrOperationNotActive, code: ErrorOperationNotActive},
		{name: "stage after terminal", state: succeededOp, event: Event{Kind: EventStage, OperationID: "op_done", Stage: StageDrain}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "stage skip", state: activeDeploy, event: Event{Kind: EventStage, OperationID: "op_active", Stage: StageStartup}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "stage same", state: activeDeploy, event: Event{Kind: EventStage, OperationID: "op_active", Stage: StageQueued}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "stage repeat", state: afterCommit, event: Event{Kind: EventStage, OperationID: "op_active", Stage: StageRouteSwap}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "succeed early", state: activeDeploy, event: Event{Kind: EventSucceed, OperationID: "op_active"}, sentinel: ErrIncompleteOperation, code: ErrorIncompleteOperation},
		{name: "succeed without operation", state: liveState("rel_old"), event: Event{Kind: EventSucceed, OperationID: "op_none"}, sentinel: ErrOperationNotActive, code: ErrorOperationNotActive},
		{name: "fail without operation", state: liveState("rel_old"), event: Event{Kind: EventFail, OperationID: "op_none"}, sentinel: ErrOperationNotActive, code: ErrorOperationNotActive},
		{name: "cancel without operation", state: liveState("rel_old"), event: Event{Kind: EventCancel, OperationID: "op_none"}, sentinel: ErrOperationNotActive, code: ErrorOperationNotActive},
		{name: "cancel failed operation", state: failedOp, event: Event{Kind: EventCancel, OperationID: "op_fail"}, sentinel: ErrOperationNotActive, code: ErrorOperationNotActive},
		{name: "retry without failure", state: activeDeploy, event: Event{Kind: EventRetry, OperationID: "op_retry"}, sentinel: ErrNoRetryableOperation, code: ErrorNoRetryableOperation},
		{name: "retry after success", state: succeededOp, event: Event{Kind: EventRetry, OperationID: "op_retry"}, sentinel: ErrNoRetryableOperation, code: ErrorNoRetryableOperation},
		{name: "health during operation", state: activeDeploy, event: Event{Kind: EventUnhealthy}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "health without release", state: State{ServiceID: "svc_1"}, event: Event{Kind: EventHealthy}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
		{name: "fail terminal operation", state: succeededOp, event: Event{Kind: EventFail, OperationID: "op_done", Failure: FailureBuild}, sentinel: ErrIllegalTransition, code: ErrorIllegalTransition},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := cloneState(tc.state)
			next, effects, err := Transition(tc.state, tc.event)
			if !errors.Is(err, tc.sentinel) {
				t.Fatalf("error = %v, want %v", err, tc.sentinel)
			}
			var typed *TransitionError
			if !errors.As(err, &typed) || typed.Code != tc.code {
				t.Fatalf("typed error = %#v, want code %q", err, tc.code)
			}
			if len(effects) != 0 {
				t.Fatalf("illegal transition effects = %v", effects)
			}
			if !statesEqual(next, tc.state) || !statesEqual(tc.state, snapshot) {
				t.Fatalf("illegal transition mutated state: got %+v want %+v", next, tc.state)
			}
		})
	}
}

func TestMissingOperationIDsRejectedAtCreation(t *testing.T) {
	cases := []struct {
		name  string
		event Event
	}{
		{name: "deploy", event: Event{Kind: EventDeploy, Release: "rel_new"}},
		{name: "build", event: Event{Kind: EventBuild, Release: "rel_new"}},
		{name: "config change", event: Event{Kind: EventConfigChange, Release: "rel_new"}},
		{name: "restart", event: Event{Kind: EventRestart, Release: "rel_new"}},
		{name: "scale", event: Event{Kind: EventScale, Release: "rel_new", Replicas: 2}},
		{name: "rollback", event: Event{Kind: EventRollback, Release: "rel_old"}},
		{name: "destroy", event: Event{Kind: EventDestroy}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := liveState("rel_old")
			next, effects, err := Transition(start, tc.event)
			if !errors.Is(err, ErrIllegalTransition) {
				t.Fatalf("error = %v, want illegal transition", err)
			}
			if len(effects) != 0 || !statesEqual(next, start) {
				t.Fatalf("missing id changed state=%+v effects=%v", next, effects)
			}
		})
	}
}

func TestMalformedOperationIDsRejectedAtCreation(t *testing.T) {
	for _, opID := range []OperationID{" ", "not-an-op", "op_", "op_bad id", "op_a\v", "op_a\f", "op_a\u00a0"} {
		start := liveState("rel_old")
		next, effects, err := Transition(start, Event{Kind: EventDeploy, OperationID: opID, Release: "rel_new"})
		if !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("deploy id %q error = %v, want illegal transition", opID, err)
		}
		if len(effects) != 0 || !statesEqual(next, start) {
			t.Fatalf("malformed id %q changed state=%+v effects=%v", opID, next, effects)
		}
		failed, _, ferr := Transition(start, Event{Kind: EventDeploy, OperationID: "op_failed", Release: "rel_new"})
		if ferr != nil {
			t.Fatalf("start failed op: %v", ferr)
		}
		failed, _, ferr = Transition(failed, Event{Kind: EventFail, OperationID: "op_failed"})
		if ferr != nil {
			t.Fatalf("fail op: %v", ferr)
		}
		if _, _, err := Transition(failed, Event{Kind: EventRetry, OperationID: opID}); !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("retry id %q error = %v, want illegal transition", opID, err)
		}
	}
}

func TestTransitionDoesNotMutateInput(t *testing.T) {
	state, _, err := Transition(liveState("rel_old"), Event{Kind: EventDeploy, OperationID: "op_deploy", Release: "rel_new"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	before := cloneState(state)
	next, effects, err := Transition(state, Event{Kind: EventStage, OperationID: "op_deploy", Stage: StageBuild})
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if !statesEqual(state, before) {
		t.Fatalf("input mutated: got %+v want %+v", state, before)
	}
	if next.Operation == state.Operation {
		t.Fatalf("output shares operation pointer with input")
	}
	next.Operation.Status = OperationCancelled
	if state.Operation.Status != OperationPending {
		t.Fatalf("mutating output changed input: %+v", state.Operation)
	}
	if len(effects) != 1 || effects[0].Kind != EffectBuild {
		t.Fatalf("effects = %v", effects)
	}
}

func TestStaleOperationEventsRejected(t *testing.T) {
	state, _, err := Transition(liveState("rel_old"), Event{Kind: EventDeploy, OperationID: "op_old", Release: "rel_new"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	state, _ = advanceTo(t, state, []Stage{StageBuild})
	state, _, err = Transition(state, Event{Kind: EventFail, OperationID: "op_old", Failure: FailureBuild})
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	state, _, err = Transition(state, Event{Kind: EventRetry, OperationID: "op_retry"})
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	cases := []struct {
		name  string
		event Event
	}{
		{name: "stage mismatched", event: Event{Kind: EventStage, OperationID: "op_old", Stage: StageBuild}},
		{name: "stage missing", event: Event{Kind: EventStage, Stage: StageBuild}},
		{name: "succeed mismatched", event: Event{Kind: EventSucceed, OperationID: "op_old"}},
		{name: "succeed missing", event: Event{Kind: EventSucceed}},
		{name: "fail mismatched", event: Event{Kind: EventFail, OperationID: "op_old", Failure: FailureBuild}},
		{name: "fail missing", event: Event{Kind: EventFail, Failure: FailureBuild}},
		{name: "cancel mismatched", event: Event{Kind: EventCancel, OperationID: "op_old"}},
		{name: "cancel missing", event: Event{Kind: EventCancel}},
		{name: "recover mismatched", event: Event{Kind: EventRecover, OperationID: "op_old"}},
		{name: "recover missing", event: Event{Kind: EventRecover}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertStaleOperation(t, state, tc.event)
		})
	}
	terminal, _, err := Transition(liveState("rel_old"), Event{Kind: EventDeploy, OperationID: "op_done", Release: "rel_new"})
	if err != nil {
		t.Fatalf("start terminal op: %v", err)
	}
	terminal, _ = advanceTo(t, terminal, stageSequence(OperationDeploy, StageCleanup))
	terminal, _, err = Transition(terminal, Event{Kind: EventSucceed, OperationID: "op_done"})
	if err != nil {
		t.Fatalf("succeed terminal op: %v", err)
	}
	terminalCases := []struct {
		name  string
		event Event
	}{
		{name: "terminal stage stale", event: Event{Kind: EventStage, OperationID: "stale", Stage: StageDrain}},
		{name: "terminal stage missing", event: Event{Kind: EventStage, Stage: StageDrain}},
		{name: "terminal succeed stale", event: Event{Kind: EventSucceed, OperationID: "stale"}},
		{name: "terminal succeed missing", event: Event{Kind: EventSucceed}},
		{name: "terminal fail stale", event: Event{Kind: EventFail, OperationID: "stale", Failure: FailureBuild}},
		{name: "terminal fail missing", event: Event{Kind: EventFail, Failure: FailureBuild}},
		{name: "terminal cancel stale", event: Event{Kind: EventCancel, OperationID: "stale"}},
		{name: "terminal cancel missing", event: Event{Kind: EventCancel}},
		{name: "terminal recover stale", event: Event{Kind: EventRecover, OperationID: "stale"}},
		{name: "terminal recover missing", event: Event{Kind: EventRecover}},
	}
	for _, tc := range terminalCases {
		t.Run(tc.name, func(t *testing.T) {
			assertStaleOperation(t, terminal, tc.event)
		})
	}
	advanced, effects, err := Transition(state, Event{Kind: EventStage, OperationID: "op_retry", Stage: StageBuild})
	if err != nil {
		t.Fatalf("matching stage event: %v", err)
	}
	if advanced.Operation.Status != OperationRunning || len(effects) != 1 {
		t.Fatalf("matching event did not advance operation=%+v effects=%v", advanced.Operation, effects)
	}
}

func assertStaleOperation(t *testing.T, state State, event Event) {
	t.Helper()
	next, effects, err := Transition(state, event)
	if !errors.Is(err, ErrStaleOperation) {
		t.Fatalf("error = %v, want stale operation", err)
	}
	var typed *TransitionError
	if !errors.As(err, &typed) || typed.Code != ErrorStaleOperation {
		t.Fatalf("typed error = %#v, want code %q", err, ErrorStaleOperation)
	}
	if len(effects) != 0 || !statesEqual(next, state) {
		t.Fatalf("stale event changed state=%+v effects=%v", next, effects)
	}
}

func TestOperationIDReuseAgainstPersistedHistory(t *testing.T) {
	state := liveState("rel_old")
	for i := 0; i < 100; i++ {
		state.UsedOperationIDs = append(state.UsedOperationIDs, OperationID(fmt.Sprintf("op_persisted_%d", i)))
	}
	next, effects, err := Transition(state, Event{Kind: EventDeploy, OperationID: "op_persisted_0", Release: "rel_new"})
	if !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("persisted reuse error = %v, want illegal transition", err)
	}
	if len(effects) != 0 || !statesEqual(next, state) {
		t.Fatalf("persisted reuse changed state=%+v effects=%v", next, effects)
	}
}

func TestOperationIDHistoryNotBounded(t *testing.T) {
	state := liveState("rel_old")
	for i := 0; i < 100; i++ {
		opID := OperationID(fmt.Sprintf("op_run_%d", i))
		var err error
		state, _, err = Transition(state, Event{Kind: EventDeploy, OperationID: opID, Release: "rel_new"})
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		state, _, err = Transition(state, Event{Kind: EventFail, OperationID: opID, Failure: FailureBuild})
		if err != nil {
			t.Fatalf("fail %d: %v", i, err)
		}
	}
	_, _, err := Transition(state, Event{Kind: EventDeploy, OperationID: "op_run_0", Release: "rel_new"})
	if !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("old id reuse error = %v, want illegal transition", err)
	}
}

func TestDeployAndBuildRequireTargetRelease(t *testing.T) {
	cases := []struct {
		name  string
		event Event
	}{
		{name: "deploy", event: Event{Kind: EventDeploy, OperationID: "op_deploy"}},
		{name: "build", event: Event{Kind: EventBuild, OperationID: "op_build"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := State{ServiceID: "svc_1", Replicas: 1}
			next, effects, err := Transition(start, tc.event)
			if !errors.Is(err, ErrIllegalTransition) {
				t.Fatalf("error = %v, want illegal transition", err)
			}
			var typed *TransitionError
			if !errors.As(err, &typed) || typed.Code != ErrorIllegalTransition {
				t.Fatalf("typed error = %#v, want code %q", err, ErrorIllegalTransition)
			}
			if len(effects) != 0 || !statesEqual(next, start) {
				t.Fatalf("missing target changed state=%+v effects=%v", next, effects)
			}
		})
	}
}

func TestPostCommitFailureRestoresPreviousHealth(t *testing.T) {
	start := liveState("rel_old")
	start.Healthy = false
	start.Service = ServiceDegraded
	state, _, err := Transition(start, Event{Kind: EventDeploy, OperationID: "op_deploy", Release: "rel_new"})
	if err != nil {
		t.Fatalf("start deploy: %v", err)
	}
	state, _ = advanceTo(t, state, []Stage{StageBuild, StageStartup, StageHealthGate, StageRouteSwap})
	state, _, err = Transition(state, Event{Kind: EventFail, OperationID: "op_deploy"})
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	if state.ActiveRelease != "rel_old" || state.Healthy {
		t.Fatalf("restored state active=%q healthy=%v", state.ActiveRelease, state.Healthy)
	}
}

func TestPurgeOnlyAllowedForDestroy(t *testing.T) {
	state, effects, err := Transition(liveState("rel_old"), Event{Kind: EventDeploy, OperationID: "op_deploy", Release: "rel_new", PurgeData: true})
	if !errors.Is(err, ErrIllegalTransition) || len(effects) != 0 || !statesEqual(state, liveState("rel_old")) {
		t.Fatalf("deploy purge error=%v state=%+v effects=%v", err, state, effects)
	}
	_, _, err = Transition(liveState("rel_old"), Event{Kind: EventDestroy, OperationID: "op_destroy_bad", Release: "rel_other"})
	if !errors.Is(err, ErrIllegalTransition) {
		t.Fatalf("destroy mismatched release error=%v", err)
	}
	state, _, err = Transition(liveState("rel_old"), Event{Kind: EventDestroy, OperationID: "op_destroy", PurgeData: true})
	if err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if state.Operation.TargetRelease != "rel_old" {
		t.Fatalf("destroy target = %q", state.Operation.TargetRelease)
	}
}

func TestRetryRequiresDistinctOperationID(t *testing.T) {
	state, _, err := Transition(liveState("rel_old"), Event{Kind: EventDeploy, Release: "rel_new", OperationID: "op_old"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	state, _, err = Transition(state, Event{Kind: EventFail, OperationID: "op_old"})
	if err != nil {
		t.Fatalf("fail: %v", err)
	}
	for _, id := range []OperationID{"", "op_old"} {
		if _, _, err := Transition(state, Event{Kind: EventRetry, OperationID: id}); !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("retry id %q error = %v", id, err)
		}
	}
}

func statesEqual(a, b State) bool {
	if a.ServiceID != b.ServiceID || a.Service != b.Service || a.ActiveRelease != b.ActiveRelease ||
		a.CandidateRelease != b.CandidateRelease || a.Replicas != b.Replicas || a.Healthy != b.Healthy ||
		a.Deleted != b.Deleted || a.LastFailure != b.LastFailure {
		return false
	}
	if (a.Operation == nil) != (b.Operation == nil) {
		return false
	}
	if a.Operation != nil && *a.Operation != *b.Operation {
		return false
	}
	if len(a.UsedOperationIDs) != len(b.UsedOperationIDs) {
		return false
	}
	for i := range a.UsedOperationIDs {
		if a.UsedOperationIDs[i] != b.UsedOperationIDs[i] {
			return false
		}
	}
	return true
}
