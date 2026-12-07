// Package process holds the records of tracked processes in the state
// location (ADR 0009, ADR 0010).
//
// Each process has a directory named after its ID:
//
//	processes/<id>/
//	  request.json     what was asked for; written once by the agent
//	  script.sh|.bat   the command text, when it was given as a script
//	  runner.ndjson    what happened; appended by the runner, one JSON line per event
//	  runner.log       what the runner printed about its own problems
//	  verdict.json     the outcome, written by the agent only when the runner could not record one
//	  stdout.log       written directly by the process (ADR 0005)
//	  stderr.log       written directly by the process
//
// Every file has exactly one writer. The agent holds no process state in
// memory: whatever it reports is read from these files, so a restarted agent
// sees the same as the one before it. The records are a contract between
// versions, because a runner started by one version of the agent can be
// served by another after an update. A reader therefore ignores fields and
// events it does not know, and names inside a record are relative to the
// process directory, which can be mounted at a different path in each
// environment (ADR 0010).
package process
