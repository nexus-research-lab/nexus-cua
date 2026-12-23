// Package operate runs short batches of desktop steps for any planner.
//
// A planner (usually a model) receives a Frame and answers with Steps. The
// Operator performs them back to back without asking again, and stops at the
// first surprise: a changed target, an uncertain action, the user taking over,
// or a new instruction. It contains no model, prompt or consent of its own.
package operate
