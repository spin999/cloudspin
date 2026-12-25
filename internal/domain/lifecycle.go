package domain

import "slices"

type Operation string

const (
	OperationDeploy   Operation = "deploy"
	OperationRollback Operation = "rollback"
	OperationDestroy  Operation = "destroy"
)

// State is a stage of a deployment, or its outcome.
type State string

const (
	StateCheckingSource   State = "CHECKING_SOURCE"
	StateBuilding         State = "BUILDING"
	StatePlanned          State = "PLANNED"
	StateApproved         State = "APPROVED"
	StateProvisioning     State = "PROVISIONING"
	StateUploading        State = "UPLOADING"
	StateAwaitingDecision State = "AWAITING_DECISION"
	StatePublishing       State = "PUBLISHING"
	StateVerifying        State = "VERIFYING"

	StateSucceeded      State = "SUCCEEDED"
	StateAwaitingMerge  State = "AWAITING_MERGE"
	StateNoChange       State = "NO_CHANGE"
	StateCancelled      State = "CANCELLED"
	StateFailed         State = "FAILED"
	StateReverted       State = "REVERTED"
	StateNeedsAttention State = "NEEDS_ATTENTION"
)

// Finished reports whether the state is an outcome rather than a stage.
func (s State) Finished() bool {
	return oneOf(s, StateSucceeded, StateAwaitingMerge, StateNoChange, StateCancelled, StateFailed, StateReverted, StateNeedsAttention)
}

// transitions lists every allowed step. Leaving NEEDS_ATTENTION means that reconciling
// with the provider settled an unknown outcome.
var transitions = map[Operation]map[State][]State{
	OperationDeploy: {
		// Skips BUILDING when a retained artifact has the same fingerprint.
		StateCheckingSource: {StateBuilding, StatePlanned, StateAwaitingMerge, StateNoChange, StateCancelled, StateFailed},
		StateBuilding:       {StatePlanned, StateCancelled, StateFailed},
		StatePlanned:        {StateApproved, StateNoChange, StateCancelled, StateFailed},
		// Skips PROVISIONING when only a new release is published.
		StateApproved:     {StateProvisioning, StateUploading, StateCancelled, StateFailed},
		StateProvisioning: {StateUploading, StateCancelled, StateFailed, StateNeedsAttention},
		StateUploading:    {StateAwaitingDecision, StatePublishing, StateCancelled, StateFailed},
		// The branch moved. Rebuilding cancels this deployment and starts another.
		StateAwaitingDecision: {StatePublishing, StateCancelled, StateFailed},
		// From here the site may have changed, so cancelling is no longer possible.
		StatePublishing: {StateVerifying, StateFailed, StateNeedsAttention},
		// FAILED applies only to a first deployment, which has nothing to restore.
		StateVerifying:      {StateSucceeded, StateReverted, StateFailed, StateNeedsAttention},
		StateNeedsAttention: {StateSucceeded, StateReverted, StateFailed},
	},
	OperationRollback: {
		StateApproved:       {StatePublishing, StateCancelled, StateFailed},
		StatePublishing:     {StateVerifying, StateFailed, StateNeedsAttention},
		StateVerifying:      {StateSucceeded, StateReverted, StateNeedsAttention},
		StateNeedsAttention: {StateSucceeded, StateReverted, StateFailed},
	},
	OperationDestroy: {
		StateApproved:       {StateProvisioning, StateCancelled, StateFailed},
		StateProvisioning:   {StateSucceeded, StateFailed, StateNeedsAttention},
		StateNeedsAttention: {StateSucceeded, StateFailed},
	},
}

// InitialState returns the state in which an operation starts.
func (o Operation) InitialState() State {
	if o == OperationDeploy {
		return StateCheckingSource
	}
	return StateApproved
}

// CheckTransition returns an INVALID_TRANSITION error unless the step is allowed.
func (o Operation) CheckTransition(from, to State) error {
	if slices.Contains(transitions[o][from], to) {
		return nil
	}
	return Errorf(CodeInvalidTransition, "A %s cannot move from %s to %s.", o, from, to)
}
