"""Run the standalone test in a job that dies with this owner."""
import ctypes as c
import subprocess, sys

kernel = c.WinDLL("kernel32", use_last_error=True)
kernel.CreateJobObjectW.restype = c.c_void_p
job = c.c_void_p(kernel.CreateJobObjectW(None, None))
assert job.value
limits = (c.c_uint32 * 36)()
limits[4] = 0x2000  # JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
assert kernel.SetInformationJobObject(job, 9, c.byref(limits), c.sizeof(limits))
assert kernel.AssignProcessToJobObject(job, c.c_void_p(-1))
subprocess.run([sys.argv[1], "-test.v", "-test.run=^TestPreparedOperations$"], timeout=180, check=True)
