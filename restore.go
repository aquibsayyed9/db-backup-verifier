package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql/v2"

	"github.com/aquibsayyed9/db-backup-verifier/internal/config"
	"github.com/aquibsayyed9/db-backup-verifier/internal/report"
)

const (
	pollEvery = 30 * time.Second
	logEvery  = 5 * time.Minute

	// testDBTimeLayout is the start time inside a test database name:
	// RestoreTest_<mode>_<yyyymmdd_hhmm>_<run id>
	testDBTimeLayout = "20060102_1504"

	// keepTag marks a copy kept by KEEP_ON_FAILURE; the leftover sweep skips it.
	keepTag = "restore-test-keep"
)

// testDBName names the database a run restores into.
func testDBName(mode, runID string, started time.Time) string {
	return fmt.Sprintf("%s%s_%s_%s", config.TestDBPrefix, mode, started.UTC().Format(testDBTimeLayout), runID)
}

// testDBStarted reads the start time back from a test database name.
func testDBStarted(name string) (time.Time, bool) {
	parts := strings.SplitN(strings.TrimPrefix(name, config.TestDBPrefix), "_", 4)
	if len(parts) < 3 {
		return time.Time{}, false
	}
	t, err := time.Parse(testDBTimeLayout, parts[1]+"_"+parts[2])
	return t, err == nil
}

type runner struct {
	cfg            config.Config
	rep            *report.Report
	testDB         string
	stage          string
	restoreStarted bool

	cred      azcore.TokenCredential
	dstDBs    *armsql.ManagedDatabasesClient
	ltrClient *armsql.LongTermRetentionManagedInstanceBackupsClient
	srcMI     *armsql.ManagedInstance
	dstMI     *armsql.ManagedInstance
}

// preflight signs in, reads both instances and checks they can be used.
// It changes nothing.
func (r *runner) preflight(ctx context.Context) error {
	cfg := r.cfg
	r.stage = "preflight"

	// DefaultAzureCredential: az login locally, managed identity in Azure
	// (AZURE_CLIENT_ID selects a user-assigned one), workload identity on AKS.
	log.Print("[preflight] signing in to Azure")
	var err error
	if r.cred, err = azidentity.NewDefaultAzureCredential(nil); err != nil {
		return fmt.Errorf("azure credential: %w", err)
	}
	if r.dstDBs, err = armsql.NewManagedDatabasesClient(cfg.DstSub, r.cred, nil); err != nil {
		return err
	}
	dstMIs, err := armsql.NewManagedInstancesClient(cfg.DstSub, r.cred, nil)
	if err != nil {
		return err
	}
	srcMIs, err := armsql.NewManagedInstancesClient(cfg.SrcSub, r.cred, nil)
	if err != nil {
		return err
	}
	if r.ltrClient, err = armsql.NewLongTermRetentionManagedInstanceBackupsClient(cfg.SrcSub, r.cred, nil); err != nil {
		return err
	}

	log.Printf("[preflight] reading target instance %s/%s", cfg.DstRG, cfg.DstMI)
	dst, err := dstMIs.Get(ctx, cfg.DstRG, cfg.DstMI, nil)
	if err != nil {
		return fmt.Errorf("read target instance: %w", err)
	}
	r.dstMI = &dst.ManagedInstance
	log.Printf("[preflight] reading source instance %s/%s", cfg.SrcRG, cfg.SrcMI)
	src, err := srcMIs.Get(ctx, cfg.SrcRG, cfg.SrcMI, nil)
	if err != nil {
		return fmt.Errorf("read source instance: %w", err)
	}
	r.srcMI = &src.ManagedInstance

	if strings.EqualFold(deref(r.srcMI.ID), deref(r.dstMI.ID)) {
		return errors.New("source and target are the same instance")
	}
	if !strings.EqualFold(deref(r.srcMI.Location), deref(r.dstMI.Location)) {
		return fmt.Errorf("source is in %s and target in %s: restores to another instance need the same region",
			deref(r.srcMI.Location), deref(r.dstMI.Location))
	}
	log.Printf("[preflight] both instances found in %s", deref(r.dstMI.Location))

	if r.cfg.DstFQDN == "" {
		if r.dstMI.Properties == nil || deref(r.dstMI.Properties.FullyQualifiedDomainName) == "" {
			return errors.New("could not read the target host name from Azure: set DST_FQDN")
		}
		r.cfg.DstFQDN = deref(r.dstMI.Properties.FullyQualifiedDomainName)
	}
	log.Printf("[preflight] target host %s", r.cfg.DstFQDN)

	if r.cfg.Mode == "ltr" {
		n, err := r.countLTRBackups(ctx)
		if err != nil {
			return err
		}
		log.Printf("[preflight] %d long-term retention backups available", n)
		if n == 0 {
			return errors.New("no long-term retention backups found for the source database")
		}
	}

	log.Print("[preflight] connecting to the target instance")
	db, err := r.openDB("master")
	if err != nil {
		return err
	}
	defer db.Close()
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := db.PingContext(pctx); err != nil {
		r.logLoginHint(ctx, err)
		return fmt.Errorf("connect to %s: %w", r.cfg.DstFQDN, err)
	}
	log.Print("[preflight] connected")
	return nil
}

func (r *runner) run(ctx context.Context) error {
	if err := r.preflight(ctx); err != nil {
		return err
	}
	cfg := r.cfg

	log.Print("[sweep] checking the target for test databases left by earlier runs")
	if err := r.sweepLeftovers(ctx); err != nil {
		log.Printf("[sweep] WARNING: could not list databases on the target: %v", err)
	}

	// ---- restore ----------------------------------------------------------------
	r.stage = "restore"
	props := &armsql.ManagedDatabaseProperties{}
	switch cfg.Mode {
	case "pitr":
		rp := time.Now().UTC().Add(-cfg.RestoreOffset).Truncate(time.Second)
		r.rep.RestorePoint = rp.Format(time.RFC3339)
		props.CreateMode = to.Ptr(armsql.ManagedDatabaseCreateModePointInTimeRestore)
		props.RestorePointInTime = to.Ptr(rp)
		srcDBID := fmt.Sprintf("%s/databases/%s", deref(r.srcMI.ID), cfg.SrcDB)
		if cfg.CrossSubscription() {
			props.CrossSubscriptionSourceDatabaseID = to.Ptr(srcDBID)
			props.CrossSubscriptionTargetManagedInstanceID = r.dstMI.ID
		} else {
			props.SourceDatabaseID = to.Ptr(srcDBID)
		}
		log.Printf("[restore] point-in-time restore of %s/%s as of %s into %s/%s",
			cfg.SrcMI, cfg.SrcDB, r.rep.RestorePoint, cfg.DstMI, r.testDB)
	case "ltr":
		id, taken, err := r.pickLTRBackup(ctx)
		if err != nil {
			return err
		}
		r.rep.LTRBackupID = id
		r.rep.RestorePoint = taken.UTC().Format(time.RFC3339)
		props.CreateMode = to.Ptr(armsql.ManagedDatabaseCreateModeRestoreLongTermRetentionBackup)
		props.LongTermRetentionBackupResourceID = to.Ptr(id)
		log.Printf("[restore] long-term retention backup taken %s into %s/%s", r.rep.RestorePoint, cfg.DstMI, r.testDB)
	}

	t0 := time.Now()
	rctx, rcancel := context.WithTimeout(ctx, cfg.RestoreTimeout)
	defer rcancel()
	poller, err := r.dstDBs.BeginCreateOrUpdate(rctx, cfg.DstRG, cfg.DstMI, r.testDB,
		armsql.ManagedDatabase{Location: r.dstMI.Location, Properties: props}, nil)
	if err != nil {
		return fmt.Errorf("start restore: %w", err)
	}
	r.restoreStarted = true
	log.Printf("[restore] accepted by Azure, waiting up to %s (progress every %s)", cfg.RestoreTimeout, logEvery)
	lastLog := time.Now()
	for !poller.Done() {
		select {
		case <-rctx.Done():
			return fmt.Errorf("restore: %w", rctx.Err())
		case <-time.After(pollEvery):
		}
		if _, err := poller.Poll(rctx); err != nil {
			if poller.Done() {
				break // terminal failure; Result returns it
			}
			log.Printf("[restore] WARNING: status check failed, retrying: %v", err)
			continue
		}
		if time.Since(lastLog) >= logEvery {
			log.Printf("[restore] still restoring, %s elapsed", time.Since(t0).Round(time.Minute))
			lastLog = time.Now()
		}
	}
	if _, err := poller.Result(rctx); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	r.rep.RestoreSeconds = int(time.Since(t0).Seconds())
	log.Printf("[restore] finished in %s", time.Since(t0).Round(time.Second))

	// ---- checks -----------------------------------------------------------------
	r.stage = "sql_connect"
	log.Printf("[sql] connecting to %s, database %s", cfg.DstFQDN, r.testDB)
	db, err := r.openDB(r.testDB)
	if err != nil {
		return err
	}
	defer db.Close()
	pctx, pcancel := context.WithTimeout(ctx, 2*time.Minute)
	err = db.PingContext(pctx)
	pcancel()
	if err != nil {
		return fmt.Errorf("connect to the restored database: %w", err)
	}

	r.stage = "checkdb"
	log.Print("[checkdb] running DBCC CHECKDB (progress every minute)")
	t0 = time.Now()
	if err := r.runCheckDB(ctx, db); err != nil {
		return err
	}
	r.rep.CheckDBSeconds = int(time.Since(t0).Seconds())
	log.Printf("[checkdb] clean: 0 allocation and 0 consistency errors, took %s", time.Since(t0).Round(time.Second))

	r.stage = "data_checks"
	t0 = time.Now()
	out, err := r.runChecks(ctx, db)
	r.rep.CheckOutput = out
	if err != nil {
		return fmt.Errorf("data checks: %w", err)
	}
	log.Printf("[checks] all passed, took %s", time.Since(t0).Round(time.Second))

	r.stage = "done"
	return nil
}

func (r *runner) listLTRBackups(ctx context.Context) ([]*armsql.ManagedInstanceLongTermRetentionBackup, error) {
	var all []*armsql.ManagedInstanceLongTermRetentionBackup
	pager := r.ltrClient.NewListByDatabasePager(deref(r.srcMI.Location), r.cfg.SrcMI, r.cfg.SrcDB, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list long-term retention backups: %w", err)
		}
		for _, b := range page.Value {
			if b != nil && b.ID != nil && b.Properties != nil && b.Properties.BackupTime != nil {
				all = append(all, b)
			}
		}
	}
	return all, nil
}

func (r *runner) countLTRBackups(ctx context.Context) (int, error) {
	all, err := r.listLTRBackups(ctx)
	return len(all), err
}

// pickLTRBackup picks one at random, so over many runs weekly, monthly and
// yearly backups all get tested.
func (r *runner) pickLTRBackup(ctx context.Context) (string, time.Time, error) {
	all, err := r.listLTRBackups(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	if len(all) == 0 {
		return "", time.Time{}, errors.New("no long-term retention backups found")
	}
	b := all[rand.IntN(len(all))]
	return *b.ID, *b.Properties.BackupTime, nil
}

// sweepLeftovers deletes test databases left by runs that died before cleanup.
// Only names with the test prefix, only on the target instance.
func (r *runner) sweepLeftovers(ctx context.Context) error {
	// No run lasts longer than its two timeouts plus an hour for data checks
	// and cleanup, so anything younger may belong to a run still in progress.
	maxAge := r.cfg.RestoreTimeout + r.cfg.CheckDBTimeout + time.Hour
	pager := r.dstDBs.NewListByInstancePager(r.cfg.DstRG, r.cfg.DstMI, nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, d := range page.Value {
			if d == nil || d.Name == nil || !strings.HasPrefix(*d.Name, config.TestDBPrefix) {
				continue
			}
			remove, why := isLeftover(*d.Name, d.Tags, time.Now(), maxAge)
			if !remove {
				log.Printf("[sweep] leaving %s: %s", *d.Name, why)
				continue
			}
			log.Printf("[sweep] removing %s: %s", *d.Name, why)
			r.dropDB(ctx, *d.Name)
		}
	}
	return nil
}

// isLeftover decides whether the sweep may delete a test database, and says why.
func isLeftover(name string, tags map[string]*string, now time.Time, maxAge time.Duration) (bool, string) {
	if _, kept := tags[keepTag]; kept {
		return false, "kept for investigation (KEEP_ON_FAILURE); delete it by hand when done"
	}
	started, ok := testDBStarted(name)
	if !ok {
		return false, "start time not readable from the name; delete it by hand if it is not in use"
	}
	age := now.Sub(started).Round(time.Minute)
	if age < maxAge {
		return false, fmt.Sprintf("started %s ago, may belong to a run still in progress (limit %s)", age, maxAge)
	}
	return true, fmt.Sprintf("started %s ago, its run is long over", age)
}

// keepDB tags a failed run's copy so later sweeps leave it for investigation.
func (r *runner) keepDB(ctx context.Context, name string) {
	p, err := r.dstDBs.BeginUpdate(ctx, r.cfg.DstRG, r.cfg.DstMI, name,
		armsql.ManagedDatabaseUpdate{Tags: map[string]*string{keepTag: to.Ptr("true")}}, nil)
	if err == nil {
		_, err = p.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: pollEvery})
	}
	if err != nil {
		log.Printf("[cleanup] WARNING: could not tag %s as kept, so a later run will delete it: %v", name, err)
		return
	}
	log.Printf("[cleanup] KEEP_ON_FAILURE: left %s on %s with tag %s; later runs will not touch it, delete it by hand when done",
		name, r.cfg.DstMI, keepTag)
}

func (r *runner) dropDB(ctx context.Context, name string) {
	if !strings.HasPrefix(name, config.TestDBPrefix) {
		log.Printf("[cleanup] refusing to delete %s: not a test database", name)
		return
	}
	if r.dstDBs == nil {
		return
	}
	log.Printf("[cleanup] deleting %s on %s", name, r.cfg.DstMI)
	t0 := time.Now()
	p, err := r.dstDBs.BeginDelete(ctx, r.cfg.DstRG, r.cfg.DstMI, name, nil)
	if err == nil {
		_, err = p.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: pollEvery})
	}
	if err != nil {
		log.Printf("[cleanup] WARNING: could not delete %s; delete it by hand or let the next run remove it: %v", name, err)
		return
	}
	log.Printf("[cleanup] deleted %s in %s", name, time.Since(t0).Round(time.Second))
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
