package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

func waitForMotion(ctx context.Context, distance, feed float64) error {
	if !finite(distance) || distance < 0 || !finite(feed) || feed <= 0 {
		return errors.New("invalid motion distance or feed rate")
	}
	wait := time.Duration(distance / feed * 60 * float64(time.Second))
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func runOutline(
	ctx context.Context,
	printer *printerClient,
	rectangle [5]point,
	start point,
	currentZ, bedSize, clearanceZ, feed float64,
	stopped func() bool,
	update func(point, float64),
) (moved bool, err error) {
	if printer == nil || ctx == nil || !finite(bedSize) || bedSize <= 0 ||
		!finite(start.x) || !finite(start.y) || start.x < 0 || start.x > bedSize || start.y < 0 || start.y > bedSize ||
		!finite(currentZ) || currentZ < 0 || currentZ > bedSize || !finite(clearanceZ) || clearanceZ < currentZ || clearanceZ > bedSize ||
		!finite(feed) || feed <= 0 || feed > maxTravelFeed {
		return false, errors.New("invalid outline motion settings")
	}
	for _, p := range rectangle {
		if !finite(p.x) || !finite(p.y) || p.x < 0 || p.x > bedSize || p.y < 0 || p.y > bedSize {
			return false, errors.New("outline exceeds printer work area")
		}
	}
	if err := printer.startFreshMotion(ctx); err != nil {
		return false, err
	}
	defer printer.EndMotion()
	if stopped != nil && stopped() {
		return false, nil
	}

	position, z := start, currentZ
	move := func(code string, distance, speed float64, next point, nextZ float64) error {
		if distance > 0 {
			moved = true
			if err := printer.SendGCode(ctx, code); err != nil {
				return err
			}
			if err := waitForMotion(ctx, distance, speed); err != nil {
				return err
			}
		}
		position, z = next, nextZ
		if update != nil {
			update(position, z)
		}
		return nil
	}

	if clearanceZ > z {
		code := fmt.Sprintf("G90\nG0 Z%.3f F1200\nM400", clearanceZ)
		if err := move(code, clearanceZ-z, 1200, position, clearanceZ); err != nil {
			return moved, err
		}
	}
	if stopped != nil && stopped() {
		return moved, nil
	}

	moveXY := func(target point) error {
		distance := math.Hypot(target.x-position.x, target.y-position.y)
		code := fmt.Sprintf("G90\nG0 X%.3f Y%.3f F%.0f\nM400", target.x, target.y, feed)
		return move(code, distance, feed, target, z)
	}
	if err := moveXY(rectangle[0]); err != nil {
		return moved, err
	}
	if stopped != nil && stopped() {
		return moved, nil
	}
	for _, corner := range rectangle[1:] {
		if err := moveXY(corner); err != nil {
			return moved, err
		}
		if stopped != nil && stopped() {
			return moved, nil
		}
	}
	if err := moveXY(start); err != nil {
		return moved, err
	}
	return moved, nil
}
