# Clearing crawl queues

## Queue storage

Each process stores its durable queue under its configured `YAGO_DATA_DIR`.
The binary default is `./data`, relative to the process working directory.

- The node stores pending orders and leases in `${YAGO_DATA_DIR}/crawlbroker.db`.
- Each crawler stores pending URLs and run state in its own `${YAGO_DATA_DIR}/crawler/frontier-v1.db`.

The package and systemd examples use `/opt/yago/data` for both services.
The Compose example uses separate `yago-data` and `yago-crawler-data` volumes.
Each volume is mounted at `/opt/yago/data` in its container.
Use each process's configured `YAGO_DATA_DIR` to find its queue.

Do not delete either database to clear a queue.
Deleting only `crawlbroker.db` can restore stale work from the legacy vault.
Stopping or restarting either service preserves its durable queue.

## Queue status

Open **Admin → Crawler**.
The crawl monitor shows these types of work:

- **Pending orders** are tasks that wait on the node for a crawler.
- **Leased orders** are tasks that the node has assigned to a crawler.
- **Pending URLs** are pages that wait in one crawl run on a crawler.

An order can be leased before its run appears in the monitor.

The node leases orders from the recrawl lane first.
After three consecutive recrawl leases, the node leases one waiting normal or automatic order.
When no normal or automatic order waits, the node continues to lease recrawl orders.
The node keeps the recrawl burst counter through a restart.
Recrawl leases do not change the automatic-order burst counter.
For normal and automatic orders, the usual FIFO and automatic-order rules apply.
A recrawl fetches one due page, while a legacy order can occupy a crawler slot for a full crawl run.
Recrawl priority lets due pages use slots before the legacy backlog occupies them.
The burst limit prevents a large due-page backlog from blocking a new crawl start.
Before each sweep, the node checks the pending recrawl lane depth.
The sweep claims no more than the available space below 256 pending orders.
The limit bounds new sweep claims, not the total of older recrawls.
When the lane is full, remaining pages keep their existing due times.
A background pass moves existing recrawl entries without changing order records.
The pass retries failed pages, resumes after a restart, and does not repeat after completion.
Existing recrawls can temporarily exceed the sweep limit during the pass.

An older node does not lease orders in the recrawl lane.
Those orders stay pending during a rollback unless an operator clears the queue.
A newer node leases them again after a roll-forward.
Orders accepted by the older node remain in its normal or automatic lane.
After roll-forward, those orders remain leaseable but do not regain recrawl priority.
If the older node clears pending orders, it leaves stale recrawl lane entries.
A connected crawler removes those entries as it requests work.
Until then, stale entries can reduce the capacity available to the sweeper.

## Clear pending orders

Select **Clear pending orders** next to the order queue status.
Review the confirmation page.
Enter `CLEAR PENDING ORDERS` in the confirmation field.
Submit the form.

The node prepares the queue and sets a deletion boundary.
The action removes orders that were pending before that boundary and remain unclaimed.
The action works without a connected crawler.
It preserves leased orders and orders accepted after that boundary.
Running crawls continue.
Indexed documents, profiles, schedules, and settings remain.

The result shows the number of removed orders.
If the operation reports a partial failure, completed removals remain.
Refresh the monitor before you try again after an interrupted request.
Run the action again to clear remaining pending orders.
New submissions and crawler claims can change the queue after the action.

## Clear a run's pending URLs

Find the run in the monitor.
Select **Cancel** in that row.
The crawler removes the run's pending URLs and rejects new links for the canceled run.
The crawler lets in-flight page processing finish before the run settles.
Other runs and indexed documents remain.

The cancellation command waits if the worker is disconnected.
**Pause** keeps pending URLs for **Resume**.
A canceled or finished run can remain in recent history.
**Restart** submits a new run.

## Retry selected quality refusals

The node logs a quality refusal at INFO with the source URL and rule.
A crawl run page also shows up to 64 recent URL outcomes and their reasons.
Both sources are bounded by their retention. They are not a complete refusal archive.
A first refusal does not create a refresh schedule.
An existing schedule can move to a longer interval after a refusal.
The node preserves any earlier stored version.

Use a retained URL list only after you review the pages and crawl permission.
Protect the list and logs as operational data.
Open **Admin → Crawler** and enter selected URLs in **Seed URLs**.
Select **Single URL** and set **Maximum depth** to `0`.
Set a finite **Maximum pages for this crawl run** under **Expert options**.
Keep robots and TLS checks enabled. Start a small run and inspect its outcomes.
Repeat with another reviewed batch only when capacity permits.
Do not start a mass recrawl.

If the URLs are absent from retained logs and run outcomes, the node cannot list
all first-time refusals. Use an independently retained authorized URL list, or
wait for discovery or an existing refresh schedule. A changed gate does not
restore a refused page without a new fetch.

## Prevent the queues from filling again

Pause or delete unwanted recurring schedules on the Crawler page.
Review **Greedy learning**, **Web-discovery crawling**, and **Link discovery** under **Admin → Configuration → Crawler**.
Recrawl schedules and API clients can also submit orders.
A recrawl order fetches the due URL only and does not follow links.
After a redirected page is stored, the node schedules the requested URL for recrawl.
The node applies the existing URL identity limit to the requested URL.
A redirect removes the stored validators of the requested URL, so its next recrawl is unconditional.
The node changes the schedule and the validators in one transaction.
If that write fails, the earlier schedule stays and the node tries to remove the earlier validators.
The redirected batch does not create or remove a schedule for the target URL.
An existing target schedule and indexed source document remain.
Schedule recording is best effort and requires a known crawl profile.
A non-positive recrawl interval removes the requested URL's schedule.
An older crawler omits the requested URL, so the node schedules the fetched URL.
An older node ignores the requested URL and schedules the fetched URL.
Disabling a producer does not remove existing orders.
