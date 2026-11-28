package worker

import "time"

// The job's time. Cloud Run kills the whole job at its task timeout, and the
// tasks run one after another, so the ones that can take long budget
// themselves and the rest must fit in what is left:
//
//	 422 s  imdbWorstCase (imdb.go)
//	 322 s  ratingsWorstCase (ratings.go)
//	 180 s  ratedRefreshBudget (refresh.go): availability of rated titles
//	------
//	 924 s  budgetedWorstCase, about 15 minutes
//
// The job is deployed with a task timeout of 1800 s (JobTaskTimeout, set in
// scripts/release-worker.sh). That leaves 876 s, about 14.5 minutes, for the
// watchlist refresh and the digest, which have no budget of their own: the
// refresh of every watchlist title takes a couple of minutes today and the
// digest less. A test checks that the script and these numbers still agree.
const (
	// JobTaskTimeout is the Cloud Run task timeout the worker job is
	// deployed with. scripts/release-worker.sh sets it; this constant only
	// states it, for the sums above and the test that checks them.
	JobTaskTimeout = 30 * time.Minute
	// budgetedWorstCase is the longest the budgeted parts of the job can run.
	budgetedWorstCase = imdbWorstCase + ratingsWorstCase + ratedRefreshBudget
	// jobTimeLeftForOthers is the least the watchlist refresh and the digest
	// must be left with, together, when every budgeted part takes as long as
	// it can.
	jobTimeLeftForOthers = 14 * time.Minute
)
