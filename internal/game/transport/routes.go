package transport

import (
	"context"
	"cybertown/internal/game/model"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"time"
)

type routeConfig struct {
	Speed  float64                     `json:"speed"`
	Routes map[string][]model.Position `json:"routes"`
}

type followupMoveJob struct {
	World               string
	Meeting             string
	Role                string
	NPC                 string
	Candidate           string
	Points              []model.Position
	Speed               float64
	StartedAt           time.Time
	PreviousActivity    string
	Origin              model.Position
	ExpectedNPCRevision int64
}

// InitRoutes seeds polyline routes used by NPC followup meetings and shuttles.
// Existing saves preserve their route rows.
func InitRoutes(ctx context.Context, db *sql.DB, world, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg routeConfig
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	if cfg.Speed <= 0 || math.IsNaN(cfg.Speed) || math.IsInf(cfg.Speed, 0) {
		return fmt.Errorf("invalid transport route speed")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, points := range cfg.Routes {
		if id == "" || len(points) < 2 {
			return fmt.Errorf("invalid transport route %q", id)
		}
		for _, p := range points {
			if math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsInf(p.X, 0) || math.IsInf(p.Y, 0) {
				return fmt.Errorf("invalid transport route coordinate in %q", id)
			}
		}
		encoded, err := json.Marshal(points)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO transport_routes(world_id,route_id,speed,points_json) VALUES(?,?,?,?) ON CONFLICT(world_id,route_id) DO NOTHING`, world, id, cfg.Speed, string(encoded)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func hasTransportRoutesTx(ctx context.Context, tx *sql.Tx, world string) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM transport_routes WHERE world_id=?)`, world).Scan(&exists)
	return exists, err
}

func loadTransportRouteTx(ctx context.Context, tx *sql.Tx, world, routeID string) ([]model.Position, float64, error) {
	var raw string
	var speed float64
	err := tx.QueryRowContext(ctx, `SELECT points_json,speed FROM transport_routes WHERE world_id=? AND route_id=?`, world, routeID).Scan(&raw, &speed)
	if err != nil {
		return nil, 0, err
	}
	var points []model.Position
	if err = json.Unmarshal([]byte(raw), &points); err != nil {
		return nil, 0, err
	}
	return points, speed, nil
}

func buildMeetRouteTx(ctx context.Context, tx *sql.Tx, world, candidate string, currentPos model.Position) ([]model.Position, float64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT points_json,speed FROM transport_routes WHERE world_id=? AND route_id LIKE ? ORDER BY route_id`, world, "meet_"+candidate+"_from_%")
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var bestPoints []model.Position
	var bestSpeed float64
	bestDist := math.Inf(1)
	for rows.Next() {
		var raw string
		var speed float64
		if err = rows.Scan(&raw, &speed); err != nil {
			return nil, 0, err
		}
		var pts []model.Position
		if err = json.Unmarshal([]byte(raw), &pts); err != nil {
			return nil, 0, err
		}
		if len(pts) < 2 {
			continue
		}
		d := math.Hypot(currentPos.X-pts[0].X, currentPos.Y-pts[0].Y)
		if d < bestDist {
			bestDist = d
			bestPoints = pts
			bestSpeed = speed
		}
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(bestPoints) < 2 {
		return nil, 0, fmt.Errorf("missing meet route for %s", candidate)
	}
	target := bestPoints[len(bestPoints)-1]
	if math.Hypot(currentPos.X-target.X, currentPos.Y-target.Y) <= 1 {
		return []model.Position{currentPos, target}, bestSpeed, nil
	}
	route := make([]model.Position, 0, len(bestPoints)+1)
	if bestDist > 1 {
		route = append(route, currentPos)
	}
	route = append(route, bestPoints...)
	return route, bestSpeed, nil
}

func saveFollowupMoveJobTx(ctx context.Context, tx *sql.Tx, job followupMoveJob) error {
	raw, err := json.Marshal(job.Points)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO followup_move_jobs(world_id,meeting_id,role,npc_id,candidate,route_json,speed,started_game_time,previous_activity,origin_x,origin_y,expected_npc_revision) VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(world_id,meeting_id,role) DO UPDATE SET npc_id=excluded.npc_id,candidate=excluded.candidate,route_json=excluded.route_json,speed=excluded.speed,started_game_time=excluded.started_game_time,previous_activity=excluded.previous_activity,origin_x=excluded.origin_x,origin_y=excluded.origin_y,expected_npc_revision=excluded.expected_npc_revision`,
		job.World, job.Meeting, job.Role, job.NPC, job.Candidate, string(raw), job.Speed, job.StartedAt.UTC().Format(time.RFC3339Nano), job.PreviousActivity, job.Origin.X, job.Origin.Y, job.ExpectedNPCRevision)
	return err
}

func readFollowupMoveJobTx(ctx context.Context, tx *sql.Tx, world, meeting, role string) (*followupMoveJob, error) {
	var j followupMoveJob
	j.World = world
	j.Meeting = meeting
	j.Role = role
	var raw, started string
	err := tx.QueryRowContext(ctx, `SELECT npc_id,candidate,route_json,speed,started_game_time,previous_activity,origin_x,origin_y,expected_npc_revision FROM followup_move_jobs WHERE world_id=? AND meeting_id=? AND role=?`, world, meeting, role).Scan(
		&j.NPC, &j.Candidate, &raw, &j.Speed, &started, &j.PreviousActivity, &j.Origin.X, &j.Origin.Y, &j.ExpectedNPCRevision,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal([]byte(raw), &j.Points); err != nil {
		return nil, err
	}
	j.StartedAt, err = time.Parse(time.RFC3339Nano, started)
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func deleteFollowupMoveJobsTx(ctx context.Context, tx *sql.Tx, world, meeting, role string) error {
	if role == "" {
		_, err := tx.ExecContext(ctx, `DELETE FROM followup_move_jobs WHERE world_id=? AND meeting_id=?`, world, meeting)
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM followup_move_jobs WHERE world_id=? AND meeting_id=? AND role=?`, world, meeting, role)
	return err
}

func restoreTravellingMerchantTx(ctx context.Context, tx *sql.Tx, world, meeting string) error {
	job, err := readFollowupMoveJobTx(ctx, tx, world, meeting, "meet")
	if err != nil || job == nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE npcs SET current_activity=?,revision=revision+1 WHERE world_id=? AND id='merchant' AND current_activity='walking_to_followup'`, job.PreviousActivity, world); err != nil {
		return err
	}
	return deleteFollowupMoveJobsTx(ctx, tx, world, meeting, "meet")
}

func reversePoints(points []model.Position) []model.Position {
	out := make([]model.Position, len(points))
	for i := range points {
		out[i] = points[len(points)-1-i]
	}
	return out
}

func shuttlePosition(approach, shuttle []model.Position, batchIndex int, batchProgress float64) (model.Position, error) {
	if batchProgress < 0 {
		batchProgress = 0
	}
	if batchProgress > 1 {
		batchProgress = 1
	}
	lenS := model.RouteLength(shuttle)
	if batchIndex == 0 && len(approach) >= 2 {
		lenA := model.RouteLength(approach)
		total := lenA + lenS
		if total <= 0 {
			return shuttle[len(shuttle)-1], nil
		}
		dist := batchProgress * total
		if dist < lenA {
			pos, _, err := model.PositionOnRoute(approach, dist)
			return pos, err
		}
		pos, _, err := model.PositionOnRoute(shuttle, dist-lenA)
		return pos, err
	}
	if len(shuttle) < 2 || lenS <= 0 {
		return model.Position{}, fmt.Errorf("shuttle route invalid")
	}
	dist := batchProgress * 2 * lenS
	if dist < lenS {
		pos, _, err := model.PositionOnRoute(reversePoints(shuttle), dist)
		return pos, err
	}
	pos, _, err := model.PositionOnRoute(shuttle, dist-lenS)
	return pos, err
}

func AdvanceFollowupMovementTx(ctx context.Context, tx *sql.Tx, world string, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT m.meeting_id FROM followup_move_jobs m JOIN transport_followups f ON f.world_id=m.world_id AND f.meeting_id=m.meeting_id WHERE m.world_id=? AND m.role='meet' AND f.phase='travelling' ORDER BY m.meeting_id`, world)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		f, err := ReadFollowup(ctx, tx, world, id)
		if err != nil || f == nil {
			if err != nil {
				return err
			}
			continue
		}
		job, err := readFollowupMoveJobTx(ctx, tx, world, id, "meet")
		if err != nil || job == nil {
			if err != nil {
				return err
			}
			continue
		}
		var mPos model.Position
		var mActivity string
		var mRev int64
		if err = tx.QueryRowContext(ctx, `SELECT position_x,position_y,current_activity,revision FROM npcs WHERE world_id=? AND id='merchant'`, world).Scan(&mPos.X, &mPos.Y, &mActivity, &mRev); err != nil {
			return err
		}
		current, err := followupInput(ctx, tx, *f)
		if err != nil {
			return err
		}
		if mActivity != "walking_to_followup" || mRev != job.ExpectedNPCRevision || !offerAvailable(current.Options, f.Offer) {
			if err = restoreTravellingMerchantTx(ctx, tx, world, id); err != nil {
				return err
			}
			resetFollowup(f)
			if err = saveFollowup(ctx, tx, *f); err != nil {
				return err
			}
			continue
		}
		elapsed := now.Sub(job.StartedAt).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		pos, arrived, err := model.PositionOnRoute(job.Points, elapsed*job.Speed)
		if err != nil {
			return err
		}
		if arrived {
			if _, err = tx.ExecContext(ctx, `UPDATE npcs SET position_x=?,position_y=?,current_activity=?,revision=revision+1 WHERE world_id=? AND id='merchant' AND revision=?`, pos.X, pos.Y, job.PreviousActivity, world, mRev); err != nil {
				return err
			}
			if err = deleteFollowupMoveJobsTx(ctx, tx, world, id, "meet"); err != nil {
				return err
			}
			f.Phase = "carrier"
			if err = saveFollowup(ctx, tx, *f); err != nil {
				return err
			}
			continue
		}
		if math.Abs(pos.X-mPos.X) > 0.01 || math.Abs(pos.Y-mPos.Y) > 0.01 {
			if _, err = tx.ExecContext(ctx, `UPDATE npcs SET position_x=?,position_y=?,revision=revision+1 WHERE world_id=? AND id='merchant' AND revision=?`, pos.X, pos.Y, world, mRev); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE followup_move_jobs SET expected_npc_revision=? WHERE world_id=? AND meeting_id=? AND role='meet'`, mRev+1, world, id); err != nil {
				return err
			}
		}
	}
	return nil
}
