package model

import (
	"fmt"
	"math"
)

// 角色初始坐标
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// RouteLength 计算折线路线的总欧氏长度。
func RouteLength(points []Position) float64 {
	var total float64
	for i := 0; i < len(points)-1; i++ {
		total += math.Hypot(points[i+1].X-points[i].X, points[i+1].Y-points[i].Y)
	}
	return total
}

// PositionOnRoute 沿折线路线计算位置，不直接向最终目的地画直线。
func PositionOnRoute(points []Position, distance float64) (Position, bool, error) {
	if len(points) < 2 {
		return Position{}, false, fmt.Errorf("route needs at least two points")
	}
	if math.IsNaN(distance) || math.IsInf(distance, 0) {
		return Position{}, false, fmt.Errorf("invalid movement distance")
	}
	for _, p := range points {
		if math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsInf(p.X, 0) || math.IsInf(p.Y, 0) {
			return Position{}, false, fmt.Errorf("invalid route coordinate")
		}
	}
	if distance <= 0 {
		return points[0], false, nil
	}
	remaining := distance
	for i := 0; i < len(points)-1; i++ {
		start := points[i]
		end := points[i+1]
		dx := end.X - start.X
		dy := end.Y - start.Y
		segment := math.Hypot(dx, dy)
		if segment == 0 {
			continue
		}
		if remaining < segment {
			ratio := remaining / segment
			return Position{
				X: start.X + dx*ratio,
				Y: start.Y + dy*ratio,
			}, false, nil
		}
		remaining -= segment
	}
	return points[len(points)-1], true, nil
}
