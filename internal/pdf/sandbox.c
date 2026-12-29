#define _GNU_SOURCE
#include "native.h"
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <sched.h>
#include <linux/audit.h>
#include <linux/close_range.h>
#include <linux/filter.h>
#include <linux/landlock.h>
#include <linux/seccomp.h>
#include <stddef.h>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <sys/resource.h>
#include <sys/syscall.h>
#include <unistd.h>

/* Policies must cover threads already started by the Go runtime. */
#if defined(__x86_64__)
#define NATIVE_ARCH AUDIT_ARCH_X86_64
#elif defined(__aarch64__)
#define NATIVE_ARCH AUDIT_ARCH_AARCH64
#else
#error "Review the worker syscall policy for this architecture"
#endif
#define ALLOW(n)                                                               \
  BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_##n, 0, 1),                         \
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW)
// The Go scheduler starts OS threads whenever a long cgo call holds the only P,
// so the worker must be able to create threads after confinement. New threads
// inherit both the filter and the Landlock domain. Forks remain denied.
#define THREAD_FLAGS                                                           \
  (CLONE_VM | CLONE_FS | CLONE_FILES | CLONE_SIGHAND | CLONE_THREAD)
// A launcher may have supplied non-CLOEXEC descriptors, including
// WAYLAND_SOCKET. The parent retains them. Only the explicitly remapped PDF,
// tile memory and pipes reach exec.
int mark_close_on_exec(void) {
  return syscall(SYS_close_range, 3, UINT_MAX, CLOSE_RANGE_CLOEXEC) < 0 ? errno
                                                                        : 0;
}
// shared_memory returns memory to share with a worker, or -1. Its size is
// sealed: a worker that could shrink it would crash the window as it reads.
int shared_memory(size_t size) {
  int fd = memfd_create("okur-tile", MFD_CLOEXEC | MFD_ALLOW_SEALING);
  if (fd < 0)
    return -1;
  if (ftruncate(fd, size) < 0 ||
      fcntl(fd, F_ADD_SEALS, F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_SEAL) < 0) {
    int err = errno;
    close(fd);
    errno = err;
    return -1;
  }
  return fd;
}
int confine(void) {
  struct rlimit limit;
  if (getrlimit(RLIMIT_AS, &limit) < 0)
    return errno;
  const rlim_t cap = (rlim_t)3 << 30;
  if (limit.rlim_cur > cap)
    limit.rlim_cur = cap;
  limit.rlim_max = limit.rlim_cur;
  if (setrlimit(RLIMIT_AS, &limit) < 0)
    return errno;
  if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) < 0)
    return errno;
  struct landlock_ruleset_attr rules = {
      .handled_access_fs =
          LANDLOCK_ACCESS_FS_EXECUTE | LANDLOCK_ACCESS_FS_READ_FILE |
          LANDLOCK_ACCESS_FS_READ_DIR | LANDLOCK_ACCESS_FS_WRITE_FILE |
          LANDLOCK_ACCESS_FS_REMOVE_DIR | LANDLOCK_ACCESS_FS_REMOVE_FILE |
          LANDLOCK_ACCESS_FS_MAKE_CHAR | LANDLOCK_ACCESS_FS_MAKE_DIR |
          LANDLOCK_ACCESS_FS_MAKE_REG | LANDLOCK_ACCESS_FS_MAKE_SOCK |
          LANDLOCK_ACCESS_FS_MAKE_FIFO | LANDLOCK_ACCESS_FS_MAKE_BLOCK |
          LANDLOCK_ACCESS_FS_MAKE_SYM | LANDLOCK_ACCESS_FS_REFER |
          LANDLOCK_ACCESS_FS_TRUNCATE};
  int fd = syscall(SYS_landlock_create_ruleset, &rules, sizeof(rules), 0);
  if (fd < 0)
    return errno;
  int rc =
      syscall(SYS_landlock_restrict_self, fd, LANDLOCK_RESTRICT_SELF_TSYNC);
  int err = errno;
  close(fd);
  if (rc < 0)
    return err;
  struct sock_filter filter[] = {
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, arch)),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, NATIVE_ARCH, 1, 0),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_fcntl, 0, 4),
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS,
               offsetof(struct seccomp_data, args[1])),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, F_GETFL, 0, 1),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_clone, 0, 5),
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS,
               offsetof(struct seccomp_data, args[0])),
      BPF_STMT(BPF_ALU | BPF_AND | BPF_K, THREAD_FLAGS),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, THREAD_FLAGS, 0, 1),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM),
      // A filter cannot read clone3's flags, which live in memory. ENOSYS makes
      // glibc's pthread_create fall back to clone, which is checked above.
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, __NR_clone3, 0, 1),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | ENOSYS),
      ALLOW(read),
      ALLOW(write),
      ALLOW(close),
      ALLOW(lseek),
      ALLOW(pread64),
      ALLOW(fstat),
      ALLOW(newfstatat),
      ALLOW(mmap),
      ALLOW(munmap),
      ALLOW(mremap),
      ALLOW(mprotect),
      ALLOW(brk),
      ALLOW(madvise),
      ALLOW(futex),
      // The Go scheduler waits for timers here. confineWorker creates the
      // epoll instance first, so epoll_create1 and epoll_ctl stay denied.
      ALLOW(epoll_pwait),
      ALLOW(clock_gettime),
      ALLOW(nanosleep),
      ALLOW(clock_nanosleep),
      ALLOW(rt_sigreturn),
      ALLOW(rt_sigprocmask),
      ALLOW(sigaltstack),
      // glibc aborts a new thread whose rseq registration fails.
      ALLOW(rseq),
      ALLOW(getpid),
      ALLOW(gettid),
      ALLOW(sched_yield),
      ALLOW(restart_syscall),
      ALLOW(exit),
      ALLOW(exit_group),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM)};
  struct sock_fprog program = {sizeof(filter) / sizeof(filter[0]), filter};
  rc = syscall(SYS_seccomp, SECCOMP_SET_MODE_FILTER, SECCOMP_FILTER_FLAG_TSYNC,
               &program);
  return rc == 0 ? 0 : rc > 0 ? EBUSY : errno;
}
