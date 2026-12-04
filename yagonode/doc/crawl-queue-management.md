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

## Prevent the queues from filling again

Pause or delete unwanted recurring schedules on the Crawler page.
Review **Greedy learning** and **Web-discovery crawling** under **Admin → Configuration → Crawler**.
Recrawl schedules and API clients can also submit orders.
A recrawl order fetches the due URL only and does not follow links.
After a redirected page is stored, the node schedules the requested URL for recrawl.
The node applies the existing URL identity limit to the requested URL.
A redirect removes the stored validators of the requested URL, so its next recrawl is unconditional.
If that validator write fails, the requested URL keeps its earlier validators.
The redirected batch does not create or remove a schedule for the target URL.
An existing target schedule and indexed source document remain.
Schedule recording is best effort and requires a known crawl profile.
A non-positive recrawl interval removes the requested URL's schedule.
An older crawler omits the requested URL, so the node schedules the fetched URL.
An older node ignores the requested URL and schedules the fetched URL.
Disabling a producer does not remove existing orders.
