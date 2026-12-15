# The PC runner

CI jobs can run on the maintainer's Windows PC. While its runner is on, all of them do;
while it is off, all of them run on GitHub's machines. Nothing needs changing by hand.

## Turning it on and off

In `tools/ci-runner` (on the maintainer's PC, `D:\nc35\ci-runner\tools\ci-runner`):

| | |
|---|---|
| `start.cmd` | On. A minimized window, "vaultdrive CI runner", shows what it does. |
| `stop.cmd` | Off, after the jobs it is running (up to about ten minutes). |
| `stop.cmd -Now` | Off at once. The unfinished runs start over on GitHub's machines. |
| `runner.ps1 status` | Is it on, and the last lines of its log (`state/runner.log`). |
| `runner.ps1 build` | Rebuild the VM image. `start` does it when the image is a week old. |

It does not start with Windows. With no job waiting it runs no VM and uses next to no
CPU or memory. All VMs together use at most 12 GB (`start.cmd -BudgetMB 4096` for one
small job at a time): three ordinary jobs (5 threads, 4 GB each) or one web app build
(12 threads, 10 GB). It starts no VM that would leave Windows short of memory or disk. When
a job has waited five minutes for either, its run goes to GitHub's machines, and new runs
do too until there is room.

Turn it off before a game or other heavy work.

Setting up another PC: Windows 11 with WSL 2 and an `Ubuntu` distribution, `gh`
signed in as the repository's owner, and in Ubuntu
`apt install qemu-system-x86 qemu-utils cloud-image-utils`.

## How jobs get there

1. The controller (`runner.ps1`) renews the repository variable `CI_PC` every minute:
   `on` and the time. It sets `off` when it stops.
2. The first job of each workflow runs `.github/ci/pc.sh` on GitHub's machines. It reads
   `CI_PC` and picks the label the other jobs run on: `vaultdrive-pc` (`vaultdrive-pc-big`
   for the web app builds), or `ubuntu-latest` when the value is older than three minutes,
   `off` or anything odd.
3. The controller sees the queued job, boots a VM for it and registers a runner good for
   that one job (a just-in-time runner). After the job the VM and its disk are deleted.

If the PC loses power or sleeps with jobs under way, `.github/workflows/pc-rescue.yml`
notices within about ten minutes (GitHub's schedules can run late) and starts those runs
over on GitHub's machines. While a job runs, the controller keeps Windows from sleeping.

These always use GitHub's machines: that first job and "CI result"; releases and the
on-premises bundles, which sign and publish; pushing the web image from main; and the
nightly runs, so they don't depend on a PC at night.

## Security

The repository is public: anyone can open a pull request whose workflow names the label
`vaultdrive-pc`. GitHub advises against self-hosted runners on public repositories for
this reason. Against that there are four layers. They back each other up; don't drop one
because the others exist.

1. **Approval.** The repository setting "Require approval for all external contributors"
   keeps a fork's workflows from starting until the owner approves them. The controller
   does not start without it. Read a fork's workflow changes before approving.
2. **No runner.** The controller boots a VM only for runs of this repository's own
   branches, started by the owner. Forks and bots (Dependabot included, whose updates
   bring in new third-party code) never cause one.
3. **The VM refuses.** GitHub could hand a foreign job to a VM booted for another job.
   `job-started.sh` runs before the job's containers and steps, and powers the VM off.
4. **The controller checks** from outside which job each VM got, and kills one that is
   busy with a job that isn't ours, usually within half a minute.

What a job, ours or not, can reach:

- It runs in a virtual machine of its own (QEMU/KVM), not a container: the jobs need Docker
  and root, which in WSL would mean every file of Windows and WSL. The VM has no shared
  folder and no port forwarded in.
- QEMU runs as the user `vdci`, locked in by systemd: it sees `/usr` and its own VM's files,
  and not the Windows drives, the homes in WSL or the sockets that start Windows programs.
  So a job that breaks out of the VM still has another wall in front of it.
- Firewall rules on that user let the VM reach public internet addresses and this PC's
  name resolver only: not the PC's own services, WSL's containers or the home network.
  `vm.sh` sets and checks them before every VM and does not start one without them.
- The maintainer's `gh` login stays on Windows. The VM gets only its one-job registration.
- A job's changes go with its disk. The VM is killed if it outlives its job.
- If the PC runs low on memory or disk, the newest VM is killed, and its job fails.

The base image is built from Ubuntu's signed image. Its warm-up runs main's code and
dependencies as a user without root, and keeps only the Go and Chromium caches.

What remains:

- A job can use the internet from the home connection's address, and might reach the home
  router through its public address. Keep the router's admin page off that side.
- A flaw in QEMU or KVM plus one in the Linux kernel could still let a job out.
- A push to a branch here runs on the PC without approval, so anyone who can push to the
  repository is trusted with that.
- A bad dependency in main could spoil the image's Go cache until the next weekly build.
- Closing the controller's window, unlike `stop.cmd`, leaves running VMs until their job
  ends or the next `start.cmd`.
