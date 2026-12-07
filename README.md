# remote-agent

An agent that runs on a system under test, carries out work sent from a remote
controller, and reports results back.

Status: early development. Milestones M0 to M3 of
[docs/plan.md](docs/plan.md) are implemented: an agent in developer mode
starts, tracks and stops processes, serves their captured output, reads and
writes files, and follows log files through rotation. See
[docs/design.md](docs/design.md) for the design.
