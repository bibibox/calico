package calico

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ---------------------------------------------------------------- Update

func (m *LocalPluginManager) Update(ctx context.Context, id string, req LocalPluginUpdateRequest) (LocalPluginUpdateResponse, error) {
	it, err := m.findByID(id)
	if err != nil {
		return LocalPluginUpdateResponse{}, err
	}
	if it.readOnly {
		return LocalPluginUpdateResponse{}, &localPluginConflictError{fmt.Sprintf("plugin %q is read-only (%s)", it.id, it.legacySource)}
	}

	// Step 1: dry_run check & diff preview.
	if req.DryRun || strings.TrimSpace(req.PreviewToken) == "" {
		var src, ref string
		if reqSource := strings.TrimSpace(req.Source); reqSource != "" {
			src = reqSource
			ref = strings.TrimSpace(req.Ref)
		} else {
			var ok bool
			var skipReason string
			src, ref, skipReason, ok = m.resolvePluginUpdateSource(it)
			if !ok {
				return LocalPluginUpdateResponse{}, &localPluginBadRequestError{skipReason}
			}
			if reqRef := strings.TrimSpace(req.Ref); reqRef != "" {
				ref = reqRef
			}
		}

		pvResp, st, stagedSrc, err := m.createPreviewDetailed(ctx, src, ref, it.id, it.meta.Subpath)
		if err != nil {
			if strings.TrimSpace(req.Source) == "" && strings.TrimSpace(req.Ref) == "" {
				m.recordPluginUpdateCheckError(it, err.Error())
				m.refreshSummaryIfChanged()
			}
			return LocalPluginUpdateResponse{}, err
		}
		mf := pvResp.Plugins[0]
		diff := mf.Diff
		allowHeal := strings.TrimSpace(req.Source) == "" && strings.TrimSpace(req.Ref) == ""
		hasUpdate, subCmp, _ := m.evaluateStagedUpdateAndHeal(ctx, it, st, stagedSrc, &mf, pvResp.Commit, allowHeal)
		if reqSource := strings.TrimSpace(req.Source); reqSource != "" {
			if _, normSrc, verr := validateSourceURLOrPath(reqSource, m.home); verr == nil {
				if !it.meta.Managed || strings.TrimSpace(it.meta.Source) != normSrc {
					hasUpdate = true
				}
			}
		}
		if reqRef := strings.TrimSpace(req.Ref); reqRef != "" && pvResp.ResolvedRef != it.meta.Ref {
			hasUpdate = true
		}
		if allowHeal {
			m.recordPluginUpdateCheckResult(it, mf.Version, pvResp.Commit, hasUpdate, subCmp.subpath != "")
			m.refreshSummaryIfChanged()
		}
		return LocalPluginUpdateResponse{
			HasUpdate:      hasUpdate,
			CurrentVersion: it.manifest.Version,
			LatestVersion:  mf.Version,
			CurrentCommit:  it.meta.Commit,
			LatestCommit:   pvResp.Commit,
			Source:         m.displaySource(src, pvResp.SourceType),
			SourceType:     pvResp.SourceType,
			Ref:            pvResp.ResolvedRef,
			PreviewToken:   pvResp.PreviewToken,
			Manifest:       &mf,
			Diff:           diff,
		}, nil
	}

	// Step 2: apply confirmed update.
	prevVersion := it.manifest.Version
	prevCommit := it.meta.Commit
	pv, err := m.takePreview(req.PreviewToken)
	if err != nil {
		return LocalPluginUpdateResponse{}, err
	}
	if pv.tempDir != "" {
		defer os.RemoveAll(pv.tempDir)
	}
	if pv.forPlugin != it.id {
		return LocalPluginUpdateResponse{}, &localPluginBadRequestError{"preview_token does not match target plugin"}
	}
	st := pv.items[it.id]
	if st == nil {
		return LocalPluginUpdateResponse{}, &localPluginNotFoundError{"staged plugin missing from preview"}
	}
	view, out, restarted, err := m.installStagedItem(ctx, pv, st, true, !req.NoRestart)
	if err != nil {
		return LocalPluginUpdateResponse{}, err
	}
	return LocalPluginUpdateResponse{
		HasUpdate:       false,
		PreviousVersion: prevVersion,
		CurrentVersion:  view.Version,
		LatestVersion:   view.Version,
		PreviousCommit:  prevCommit,
		CurrentCommit:   pv.commit,
		LatestCommit:    pv.commit,
		Source:          m.displaySource(pv.source, pv.sourceType),
		SourceType:      pv.sourceType,
		Ref:             pv.ref,
		Restarted:       restarted,
		Plugin:          &view,
		Output:          out,
	}, nil
}

func summarizeBatchUpdateItems(items []LocalPluginBatchUpdateItem) LocalPluginBatchUpdateSummary {
	sum := LocalPluginBatchUpdateSummary{Total: len(items)}
	for _, it := range items {
		switch it.Status {
		case "update_available":
			sum.UpdateAvailable++
		case "updated":
			sum.Updated++
		case "up_to_date":
			sum.UpToDate++
		case "skipped":
			sum.Skipped++
		case "failed":
			sum.Failed++
		}
	}
	return sum
}

// UpdateAll checks or updates all installed plugins that have recorded sources.
// Plugins sharing the same canonical (source, ref) are staged once per batch,
// manual/untracked/read-only plugins are cleanly skipped without error, and
// per-plugin failures are isolated so healthy plugins still complete.
func (m *LocalPluginManager) UpdateAll(ctx context.Context, req LocalPluginBatchUpdateRequest) (LocalPluginBatchUpdateResponse, error) {
	// Step 1: dry_run check & diff preview across all installed plugins.
	if req.DryRun || strings.TrimSpace(req.PreviewToken) == "" {
		return m.previewUpdateAll(ctx)
	}
	// Step 2: apply confirmed batch update using one-time preview token.
	return m.applyUpdateAll(ctx, req)
}

func (m *LocalPluginManager) previewUpdateAll(ctx context.Context) (LocalPluginBatchUpdateResponse, error) {
	discovered, loadErrs := m.discover()
	if loadErrs == nil {
		loadErrs = []LocalPluginLoadError{}
	}
	if len(discovered) == 0 {
		return LocalPluginBatchUpdateResponse{
			DryRun:  true,
			Items:   []LocalPluginBatchUpdateItem{},
			Errors:  loadErrs,
			Summary: LocalPluginBatchUpdateSummary{},
		}, nil
	}

	type sourceGroup struct {
		key        string
		source     string
		sourceType string
		ref        string
		indices    []int
	}

	items := make([]LocalPluginBatchUpdateItem, len(discovered))
	groupsByKey := map[string]*sourceGroup{}
	var groupOrder []string

	for i, it := range discovered {
		base := LocalPluginBatchUpdateItem{
			ID:             it.id,
			Name:           it.manifest.Name,
			Kind:           it.manifest.Kind,
			CurrentVersion: it.manifest.Version,
			CurrentCommit:  it.meta.Commit,
			Subpath:        it.meta.Subpath,
		}
		if it.permError != "" {
			base.Status = "failed"
			base.Error = redactPluginText(m.secrets, it.permError)
			items[i] = base
			continue
		}
		src, ref, skipReason, ok := m.resolvePluginUpdateSource(it)
		if !ok {
			base.Status = "skipped"
			base.SkipReason = skipReason
			items[i] = base
			m.clearPluginUpdateCache(it.id)
			continue
		}
		srcType, normSrc, vErr := validateSourceURLOrPath(src, m.home)
		if vErr != nil {
			base.Status = "failed"
			base.Source = m.displaySource(src, inferPluginSourceType(src))
			base.SourceType = inferPluginSourceType(src)
			base.Ref = ref
			base.Error = redactPluginText(m.secrets, vErr.Error())
			items[i] = base
			m.recordPluginUpdateCheckError(it, base.Error)
			continue
		}
		if err := validateGitRef(ref); err != nil {
			base.Status = "failed"
			base.Source = m.displaySource(normSrc, srcType)
			base.SourceType = srcType
			base.Ref = ref
			base.Error = redactPluginText(m.secrets, err.Error())
			items[i] = base
			m.recordPluginUpdateCheckError(it, base.Error)
			continue
		}
		base.Source = m.displaySource(normSrc, srcType)
		base.SourceType = srcType
		base.Ref = ref
		items[i] = base

		key := srcType + "\x00" + normSrc + "\x00" + ref
		grp := groupsByKey[key]
		if grp == nil {
			grp = &sourceGroup{
				key:        key,
				source:     normSrc,
				sourceType: srcType,
				ref:        ref,
			}
			groupsByKey[key] = grp
			groupOrder = append(groupOrder, key)
		}
		grp.indices = append(grp.indices, i)
	}

	stagedSources := map[string]*stagedSourceResult{}
	sourceKeyByID := map[string]string{}
	stagedByID := map[string]*stagedPreviewItem{}
	usedSourceKeys := map[string]bool{}
	requiresConfirmation := false

	cleanupUnused := func() {
		for k, src := range stagedSources {
			if !usedSourceKeys[k] && src != nil && src.tempDir != "" {
				_ = os.RemoveAll(src.tempDir)
				src.tempDir = ""
				delete(stagedSources, k)
			}
		}
	}

	for _, key := range groupOrder {
		grp := groupsByKey[key]
		stagedSrc, err := m.stageSourceReadOnly(ctx, grp.source, grp.ref)
		if err != nil {
			msg := redactPluginText(m.secrets, err.Error())
			for _, idx := range grp.indices {
				items[idx].Status = "failed"
				items[idx].Error = msg
				m.recordPluginUpdateCheckError(discovered[idx], msg)
			}
			continue
		}
		srcCopy := stagedSrc
		stagedSources[key] = &srcCopy

		stagedList, scanErr := m.scanStagedManifests(stagedSrc.resolvedDir)
		if stagedSrc.repoSubpath != "" {
			for _, st := range stagedList {
				st.subpath = joinRepoSubpath(stagedSrc.repoSubpath, st.subpath)
			}
		}

		for _, idx := range grp.indices {
			it := discovered[idx]
			items[idx].Source = m.displaySource(stagedSrc.source, stagedSrc.sourceType)
			items[idx].SourceType = stagedSrc.sourceType
			items[idx].Ref = stagedSrc.resolvedRef
			items[idx].LatestCommit = stagedSrc.commit

			st := m.findStagedItemForPlugin(stagedSrc.resolvedDir, it.id, it.meta.Subpath, stagedList)
			if st != nil && stagedSrc.repoSubpath != "" && !slices.Contains(stagedList, st) {
				st.subpath = joinRepoSubpath(stagedSrc.repoSubpath, st.subpath)
			}
			if st == nil {
				items[idx].Status = "failed"
				if scanErr != nil {
					items[idx].Error = redactPluginText(m.secrets, scanErr.Error())
				} else {
					items[idx].Error = fmt.Sprintf("plugin %q not found in source %s", it.id, items[idx].Source)
				}
				m.recordPluginUpdateCheckError(it, items[idx].Error)
				continue
			}

			m.populateStagedSubpathState(ctx, stagedSrc, st)
			mf := m.buildPreviewManifest(st, it)
			diff := mf.Diff
			hasUpd, subCmp, _ := m.evaluateStagedUpdateAndHeal(ctx, it, st, stagedSrc, &mf, stagedSrc.commit, true)
			items[idx].CurrentCommit = it.meta.Commit
			items[idx].LatestVersion = mf.Version
			items[idx].Subpath = st.subpath
			items[idx].HasUpdate = hasUpd
			items[idx].Manifest = &mf
			items[idx].Diff = diff
			m.recordPluginUpdateCheckResult(it, mf.Version, stagedSrc.commit, hasUpd, subCmp.subpath != "")
			if hasUpd {
				items[idx].Status = "update_available"
				sourceKeyByID[it.id] = key
				stagedByID[it.id] = st
				usedSourceKeys[key] = true
				if diff != nil && diff.RequiresConfirmation {
					requiresConfirmation = true
				}
			} else {
				items[idx].Status = "up_to_date"
			}
		}
	}

	cleanupUnused()
	m.refreshSummaryIfChanged()

	summary := summarizeBatchUpdateItems(items)
	var previewToken string
	if summary.UpdateAvailable > 0 {
		tok, err := randomHexToken(24)
		if err != nil {
			for _, src := range stagedSources {
				if src != nil && src.tempDir != "" {
					_ = os.RemoveAll(src.tempDir)
				}
			}
			return LocalPluginBatchUpdateResponse{}, err
		}
		previewToken = tok
		bpv := &pendingBatchUpdatePreview{
			token:         tok,
			createdAt:     time.Now(),
			sources:       stagedSources,
			items:         slices.Clone(items),
			loadErrors:    slices.Clone(loadErrs),
			sourceKeyByID: sourceKeyByID,
			stagedByID:    stagedByID,
		}
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			bpv.cleanupTempDirs()
			return LocalPluginBatchUpdateResponse{}, errors.New("plugin manager stopped")
		}
		m.pruneExpiredPreviewsLocked(time.Now())
		m.batchPreviews[tok] = bpv
		m.mu.Unlock()
	}

	return LocalPluginBatchUpdateResponse{
		DryRun:               true,
		PreviewToken:         previewToken,
		RequiresConfirmation: requiresConfirmation,
		Items:                items,
		Errors:               loadErrs,
		Summary:              summary,
	}, nil
}

func (m *LocalPluginManager) applyUpdateAll(ctx context.Context, req LocalPluginBatchUpdateRequest) (LocalPluginBatchUpdateResponse, error) {
	bpv, err := m.takeBatchPreview(req.PreviewToken)
	if err != nil {
		return LocalPluginBatchUpdateResponse{}, err
	}
	defer bpv.cleanupTempDirs()

	var selectedSet map[string]bool
	if len(req.SelectedIDs) > 0 {
		selectedSet = map[string]bool{}
		for _, rawID := range req.SelectedIDs {
			id := strings.ToLower(strings.TrimSpace(rawID))
			if id == "" {
				continue
			}
			if bpv.stagedByID[id] == nil {
				return LocalPluginBatchUpdateResponse{}, &localPluginBadRequestError{fmt.Sprintf("selected plugin %q is not pending update in this preview", rawID)}
			}
			selectedSet[id] = true
		}
	}

	results := make([]LocalPluginBatchUpdateItem, 0, len(bpv.items))
	for _, planned := range bpv.items {
		res := planned
		if planned.Status != "update_available" {
			results = append(results, res)
			continue
		}
		if selectedSet != nil && !selectedSet[planned.ID] {
			res.Status = "skipped"
			res.HasUpdate = false
			res.SkipReason = "not selected"
			results = append(results, res)
			continue
		}

		st := bpv.stagedByID[planned.ID]
		src := bpv.sources[bpv.sourceKeyByID[planned.ID]]
		if st == nil || src == nil {
			res.Status = "failed"
			res.Error = "staged plugin source missing from batch preview"
			results = append(results, res)
			continue
		}

		pv := &pendingPluginPreview{
			source:     src.source,
			sourceType: src.sourceType,
			repoURL:    src.repoURL,
			ref:        src.resolvedRef,
			commit:     src.commit,
			forPlugin:  planned.ID,
		}
		view, out, restarted, ierr := m.installStagedItem(ctx, pv, st, true, !req.NoRestart)
		if ierr != nil {
			res.Status = "failed"
			res.Error = redactPluginText(m.secrets, ierr.Error())
			res.Output = out
			if view.ID != "" {
				vCopy := view
				res.Plugin = &vCopy
			}
			results = append(results, res)
			continue
		}

		vCopy := view
		res.Status = "updated"
		res.HasUpdate = false
		res.LatestVersion = view.Version
		res.LatestCommit = src.commit
		res.Restarted = restarted
		res.Plugin = &vCopy
		res.Output = out
		results = append(results, res)
	}

	loadErrs := bpv.loadErrors
	if loadErrs == nil {
		loadErrs = []LocalPluginLoadError{}
	}
	return LocalPluginBatchUpdateResponse{
		DryRun:  false,
		Items:   results,
		Errors:  loadErrs,
		Summary: summarizeBatchUpdateItems(results),
	}, nil
}

// ---------------------------------------------------------------- Uninstall

func (m *LocalPluginManager) Uninstall(ctx context.Context, id string, keepConfig bool) error {
	it, err := m.findByID(id)
	if err != nil {
		return err
	}
	if it.readOnly {
		return &localPluginConflictError{fmt.Sprintf("只读投影项不可通过界面卸载，请手动管理文件：%s", it.legacySource)}
	}
	lk := m.lockFor(it.id)
	lk.Lock()
	defer lk.Unlock()

	// Verify target path is strictly a direct child of ~/.calico/plugins/.
	expectedDir := filepath.Join(m.pluginsRoot(), it.id)
	if filepath.Clean(it.dir) != filepath.Clean(expectedDir) {
		return &localPluginBadRequestError{"refusing to uninstall path outside ~/.calico/plugins/"}
	}

	// Best-effort stop running service first.
	_, _, stopCmd, _, _ := m.effectiveCommands(&it.manifest)
	if len(stopCmd) > 0 && it.permError == "" {
		_, _, _, _ = m.runPluginCmd(ctx, it, stopCmd, localPluginActionTimeout, nil)
	}

	// Run optional uninstall_cmd before removing files.
	if len(it.manifest.UninstallCmd) > 0 && it.permError == "" {
		_, stderr, _, rerr := m.runPluginCmd(ctx, it, it.manifest.UninstallCmd, localPluginInstallTimeout, nil)
		if rerr != nil {
			errTxt := firstRedactedLine(m.secrets, stderr, 200)
			if errTxt == "" {
				errTxt = redactPluginText(m.secrets, rerr.Error())
			}
			return fmt.Errorf("uninstall_cmd failed: %s", errTxt)
		}
	}

	cfgPath, cfgErr := m.resolveConfigPath(it)
	backupPath := filepath.Join(m.configBackupsRoot(), it.id+".config.json")
	if keepConfig {
		if cfgErr == nil && isWithinDir(cfgPath, it.resolvedDir) {
			if b, err := os.ReadFile(cfgPath); err == nil {
				_ = writeFileAtomic0600(backupPath, b)
			}
		}
	} else {
		_ = os.Remove(backupPath)
		if cfgErr == nil && (isWithinDir(cfgPath, it.resolvedDir) || isWithinDir(cfgPath, m.calicoDir)) {
			_ = os.Remove(cfgPath)
		}
		if m.secrets != nil {
			_ = m.secrets.Delete(m.secretNamespace(it.id))
		}
	}

	// Remove symlink (unlink only, NEVER delete symlink target) or managed directory.
	lfi, err := os.Lstat(expectedDir)
	if err != nil {
		return err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(expectedDir); err != nil {
			return err
		}
	} else {
		if !it.meta.Managed {
			// Verify directory only sits under ~/.calico/plugins/<id> and remove safely.
			if !isWithinDir(expectedDir, m.pluginsRoot()) {
				return &localPluginBadRequestError{"refusing to delete unmanaged directory outside plugins root"}
			}
		}
		if err := os.RemoveAll(expectedDir); err != nil {
			return err
		}
	}

	if m.integrations != nil && it.manifest.Kind == "provider" {
		m.integrations.Unregister(it.id)
	}
	m.clearPluginUpdateCache(it.id)
	m.invalidateCache(it.id)
	m.refreshSummaryAsync(ctx)
	return nil
}
