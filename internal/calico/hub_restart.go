package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

const (
	hubRestartDrainTimeout  = 1500 * time.Millisecond
	hubRestartResponseDrain = 150 * time.Millisecond
	kvHubRestartCheckpoint  = "hub_restart_checkpoint"
)

var errHubRestartDeliveriesBusy = errors.New("Hub deliveries are still in flight")

// Disk state handed to the next executable in this process. PID and version
// keep an abandoned cutover from restoring old acknowledgements on a cold start.
type hubRestartCheckpoint struct {
	PID          int                                 `json:"pid"`
	Version      string                              `json:"version"`
	Turn         routerActiveTurnCheckpoint          `json:"turn"`
	AskedChat    bool                                `json:"asked_chat"`
	LastPrompts  []string                            `json:"last_prompts,omitempty"`
	PendingAck   []pendingRouterDelivery             `json:"pending_ack,omitempty"`
	Retries      int                                 `json:"retries,omitempty"`
	RetryAt      time.Time                           `json:"retry_at,omitempty"`
	RetryWasChat bool                                `json:"retry_was_chat,omitempty"`
	NetRebuild   bool                                `json:"net_rebuild,omitempty"`
	EngineSwitch *pendingEngineSwitch                `json:"engine_switch,omitempty"`
	WorkerAcks   map[string]workerDeliveryCheckpoint `json:"worker_acks,omitempty"`
}

type workerDeliveryCheckpoint struct {
	DeliveredAt     time.Time                `json:"delivered_at"`
	Prompt          string                   `json:"prompt"`
	PaneID          string                   `json:"pane_id"`
	PreUserCnt      int                      `json:"pre_user_cnt"`
	TriggerIDs      []string                 `json:"trigger_ids,omitempty"`
	Attempts        int                      `json:"attempts,omitempty"`
	EnterSent       bool                     `json:"enter_sent,omitempty"`
	EmptyGraceUntil time.Time                `json:"empty_grace_until,omitempty"`
	PromptAt        time.Time                `json:"prompt_at"`
	TurnAt          time.Time                `json:"turn_at"`
	Baseline        workerBaselineCheckpoint `json:"baseline"`
}

type workerBaselineCheckpoint struct {
	DeliveredAt       time.Time `json:"delivered_at"`
	LastTurnID        string    `json:"last_turn_id,omitempty"`
	LastAssistantAt   int64     `json:"last_assistant_at,omitempty"`
	LastActivityAt    int64     `json:"last_activity_at,omitempty"`
	MsgCount          int       `json:"msg_count,omitempty"`
	UserCount         int       `json:"user_count,omitempty"`
	RawAssistantCount int       `json:"raw_assistant_count,omitempty"`
	EmptyAlerted      bool      `json:"empty_alerted,omitempty"`
	Resumed           bool      `json:"resumed,omitempty"`
}

func (sp *Super) hubRestartCheckpointLocked(target string) *hubRestartCheckpoint {
	cp := &hubRestartCheckpoint{
		PID: os.Getpid(), Version: target,
		Turn: routerActiveTurnCheckpoint{
			AskedAt:      sp.routerAskedAt,
			PaneID:       sp.routerTurnPane,
			Session:      sp.routerTurnSession,
			PreUserCnt:   sp.routerTurnPreUserCnt,
			Triggers:     append([]string(nil), sp.routerTurnTriggers...),
			DeliverAfter: cloneDeliverAfter(sp.routerTurnDeliverAfter),
			Delivery:     sp.routerInterruptedDelivery,
		},
		AskedChat:    sp.routerAskedChat,
		LastPrompts:  append([]string(nil), sp.routerLastPrompts...),
		PendingAck:   append([]pendingRouterDelivery(nil), sp.routerPendingAck...),
		Retries:      sp.routerRetries,
		RetryAt:      sp.routerRetryNextAt,
		RetryWasChat: sp.routerRetryWasChat,
		NetRebuild:   sp.routerNeedsNetRebuild,
		EngineSwitch: sp.pendingEngineSwitch,
	}
	if len(sp.workerPendingAck) > 0 {
		cp.WorkerAcks = make(map[string]workerDeliveryCheckpoint, len(sp.workerPendingAck))
		for name, ack := range sp.workerPendingAck {
			base := sp.workerBaseline[name]
			cp.WorkerAcks[name] = workerDeliveryCheckpoint{
				DeliveredAt: ack.deliveredAt, Prompt: ack.prompt, PaneID: ack.paneID,
				PreUserCnt: ack.preUserCnt, TriggerIDs: ack.triggerIDs, Attempts: ack.attempts,
				EnterSent: ack.enterSent, EmptyGraceUntil: ack.emptyGraceUntil,
				PromptAt: sp.workerPromptAt[name], TurnAt: sp.workerTurnAt[name],
				Baseline: workerBaselineCheckpoint{
					DeliveredAt: base.deliveredAt, LastTurnID: base.lastTurnID, LastAssistantAt: base.lastAssistantAt,
					LastActivityAt: base.lastActivityAt, MsgCount: base.msgCount, UserCount: base.userCount,
					RawAssistantCount: base.rawAssistantCount, EmptyAlerted: base.emptyAlerted, Resumed: base.resumed,
				},
			}
		}
	}
	return cp
}

func (sp *Super) loadHubRestartCheckpointLocked() bool {
	if sp.db == nil {
		return false
	}
	var raw string
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, kvHubRestartCheckpoint).Scan(&raw) != nil {
		return false
	}
	if _, err := sp.db.Exec(`DELETE FROM kv WHERE k=?`, kvHubRestartCheckpoint); err != nil {
		log.Printf("clear Hub restart checkpoint: %v", err)
	}
	var cp hubRestartCheckpoint
	if json.Unmarshal([]byte(raw), &cp) != nil || cp.PID != os.Getpid() || cp.Version != version {
		return false
	}
	sp.routerAskedAt = cp.Turn.AskedAt
	sp.routerAskedChat = cp.AskedChat
	sp.routerTurnTriggers = cp.Turn.Triggers
	sp.routerTurnDeliverAfter = cp.Turn.DeliverAfter
	sp.routerTurnPane = cp.Turn.PaneID
	sp.routerTurnSession = cp.Turn.Session
	sp.routerTurnPreUserCnt = cp.Turn.PreUserCnt
	sp.restoreRouterDeliveryCheckpointLocked(&cp.Turn)
	for _, p := range cp.LastPrompts {
		sp.recordRouterPromptLocked(p)
	}
	sp.routerPendingAck = cp.PendingAck
	for _, ack := range cp.PendingAck {
		sp.routerAckSeq = max(sp.routerAckSeq, ack.Seq)
	}
	sp.routerRetries = cp.Retries
	sp.routerRetryNextAt = cp.RetryAt
	sp.routerRetrying = !cp.RetryAt.IsZero()
	sp.routerRetryWasChat = cp.RetryWasChat
	sp.routerNeedsNetRebuild = cp.NetRebuild
	if !cp.Turn.AskedAt.IsZero() || len(cp.PendingAck) > 0 {
		cp.Turn.hotRestart = true
		sp.routerRestoredTurn = &cp.Turn
	}
	sp.pendingEngineSwitch = cp.EngineSwitch
	if cp.EngineSwitch != nil {
		sp.pendingEngineSwitchSeq = cp.EngineSwitch.Seq
	}
	for name, saved := range cp.WorkerAcks {
		w := sp.st.Workers[name]
		if w == nil || w.Ended || w.Stopped {
			continue
		}
		sp.workerPendingAck[name] = pendingWorkerDelivery{
			deliveredAt: saved.DeliveredAt, prompt: saved.Prompt, paneID: saved.PaneID,
			preUserCnt: saved.PreUserCnt, triggerIDs: saved.TriggerIDs, attempts: saved.Attempts,
			enterSent: saved.EnterSent, emptyGraceUntil: saved.EmptyGraceUntil,
		}
		sp.workerPromptAt[name] = saved.PromptAt
		sp.workerTurnAt[name] = saved.TurnAt
		base := saved.Baseline
		sp.workerBaseline[name] = workerTurnBaseline{
			deliveredAt: base.DeliveredAt, lastTurnID: base.LastTurnID, lastAssistantAt: base.LastAssistantAt,
			lastActivityAt: base.LastActivityAt, msgCount: base.MsgCount, userCount: base.UserCount,
			rawAssistantCount: base.RawAssistantCount, emptyAlerted: base.EmptyAlerted, resumed: base.Resumed,
		}
		sp.recordWorkerPromptLocked(name, saved.Prompt)
	}
	return true
}

func (sp *Super) finishHubDelivery() {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.hubDeliveries--
	if sp.hubDeliveries == 0 {
		if sp.hubDeliveriesDrained != nil {
			close(sp.hubDeliveriesDrained)
			sp.hubDeliveriesDrained = nil
		}
		if !sp.hubUpdating {
			sp.notifyPendingUpdateWakeLocked()
		}
	}
}

func (sp *Super) waitForHubDeliveries(ctx context.Context) error {
	sp.mu.Lock()
	if sp.hubDeliveries == 0 {
		sp.mu.Unlock()
		return nil
	}
	drained := make(chan struct{})
	sp.hubDeliveriesDrained = drained
	sp.mu.Unlock()
	defer func() {
		sp.mu.Lock()
		if sp.hubDeliveriesDrained == drained {
			sp.hubDeliveriesDrained = nil
		}
		sp.mu.Unlock()
	}()
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return errHubRestartDeliveriesBusy
	}
}

func (sp *Super) resumeRouterRetryLocked() {
	if sp.routerRetrying && sp.routerRetryTimer == nil && !sp.routerRetryNextAt.IsZero() {
		sp.scheduleRouterRetryLocked(max(0, time.Until(sp.routerRetryNextAt)), sp.routerRetryWasChat)
	}
}

func (sp *Super) releaseHubRestartLocked() {
	sp.hubUpdating = false
	sp.resumeRouterRetryLocked()
}

// cutOverHub runs with the restart reservation and selfUpdateMu held. A
// bounded drain covers RPCs and their SQLite-visible outcomes together.
func (s *Server) cutOverHub(staged, exe, target string, acknowledge func()) (retErr error) {
	sp := s.sup
	ctx, cancel := context.WithTimeout(context.Background(), hubRestartDrainTimeout)
	defer cancel()
	if err := sp.waitForHubDeliveries(ctx); err != nil {
		return err
	}
	if s.auths != nil {
		if err := s.auths.save(); err != nil {
			return fmt.Errorf("保存设备表失败：%w", err)
		}
	}

	sp.flushMu.Lock()
	checkpointWritten := false
	defer func() {
		if retErr == nil {
			return // restart owns the final snapshot locks
		}
		if checkpointWritten {
			if _, err := sp.db.Exec(`DELETE FROM kv WHERE k=?`, kvHubRestartCheckpoint); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("清除 Hub 重启状态失败：%w", err))
			}
			delete(sp.saved.kv, kvHubRestartCheckpoint)
		}
		sp.flushMu.Unlock()
	}()
	for {
		// The checkpoint and trigger changes must commit in the same SQLite
		// transaction. Ingress can continue until the last snapshot is ready.
		if sp.db != nil {
			err := sp.flushLocked(true, func(snap *State) {
				snap.hubRestart = sp.hubRestartCheckpointLocked(target)
			}, nil)
			if err != nil {
				return fmt.Errorf("保存 Hub 状态失败：%w", err)
			}
			checkpointWritten = true
		}
		sp.mu.Lock()
		if !sp.dirty || sp.db == nil {
			break
		}
		sp.mu.Unlock()
		if ctx.Err() != nil {
			return errors.New("保存 Hub 状态超时，请稍后重试更新")
		}
	}

	// Hold the final snapshot stable through exec so an ingress request
	// cannot acknowledge a write against memory that is about to go away.
	if err := os.Rename(staged, exe); err != nil {
		sp.mu.Unlock()
		return &updateFileError{dir: filepath.Dir(exe), err: err}
	}
	exec := execUpdated
	restart := func() {
		defer sp.flushMu.Unlock()
		defer sp.mu.Unlock()
		exec(exe)
	}
	log.Printf("hub update %s → %s; restarting", version, target)
	if acknowledge != nil {
		acknowledge()
		// Let the handler return so net/http can finish the response.
		time.AfterFunc(hubRestartResponseDrain, restart)
	} else {
		// A queued cutover runs in the updater goroutine and can race its 202 receipt.
		time.Sleep(hubRestartResponseDrain)
		restart()
	}
	return nil
}
