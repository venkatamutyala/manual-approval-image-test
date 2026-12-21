package main

type approvalStatus string

const (
	approvalStatusPending  approvalStatus = "Pending"
	approvalStatusApproved approvalStatus = "Approved"
	approvalStatusDenied   approvalStatus = "Denied"
)

// outcome is the final result, written to the approval-status output.
type outcome string

const (
	outcomeApproved  outcome = "approved"
	outcomeDenied    outcome = "denied"
	outcomeCancelled outcome = "cancelled"
	outcomeTimedOut  outcome = "timed-out"
	outcomeError     outcome = "error"
)

// exitCode: only approved, or denied with fail-on-denial off, lets the step pass.
func (o outcome) exitCode(failOnDenial bool) int {
	if o == outcomeApproved || (o == outcomeDenied && !failOnDenial) {
		return 0
	}
	return 1
}
