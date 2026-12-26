package linkdiscovery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	targetsPerVisit = 64
	originRest      = 24 * time.Hour
	lastOfOrigin    = "/\xff"
)

func (s *Sweep) originAfter(ctx context.Context, origin string) (string, error) {
	after := ""
	if origin != "" {
		after = origin + lastOfOrigin
	}
	targets, err := s.targets.LinkTargetsAfter(ctx, after, 1)
	if err != nil {
		return "", fmt.Errorf("find next origin: %w", err)
	}
	if len(targets) == 0 {
		return "", nil
	}

	return originOf(targets[0].URL), nil
}

func originOf(target string) string {
	scheme, rest, _ := strings.Cut(target, "://")
	host, _, _ := strings.Cut(rest, "/")
	if rest == "" {
		return target
	}

	return scheme + "://" + host
}

func (s *Sweep) visit(
	ctx context.Context,
	origin string,
	request PageRequest,
	moved map[string]position,
) (bool, error) {
	current, err := s.position(ctx, origin)
	if err != nil {
		return false, err
	}
	if time.Now().Before(current.RestsUntil) {
		return false, nil
	}
	page, reached, err := s.nextPage(ctx, origin, current)
	if err != nil {
		return false, err
	}
	accepted := false
	if page != "" {
		accepted, err = request(ctx, page)
		if err != nil {
			return false, fmt.Errorf("request discovered page: %w", err)
		}
	}
	moved[origin] = reached

	return accepted, nil
}

func (s *Sweep) nextPage(
	ctx context.Context,
	origin string,
	current position,
) (string, position, error) {
	root := origin + "/"
	if current.After == "" {
		current = position{After: root, InKeyOrder: current.InKeyOrder}
		crawled, err := s.crawled(ctx, root)
		if err != nil || !crawled {
			return root, current, err
		}
	}
	targets, err := s.targetsOfOrigin(ctx, root, current.After)
	if err != nil {
		return "", position{}, err
	}
	if len(targets) == 0 {
		return "", position{
			RestsUntil: time.Now().Add(originRest), InKeyOrder: !current.InKeyOrder,
		}, nil
	}
	for _, page := range followedTargets(targets, current.InKeyOrder) {
		crawled, err := s.crawled(ctx, page)
		if err != nil || !crawled {
			return page, position{After: page, InKeyOrder: current.InKeyOrder}, err
		}
	}

	return "", position{
		After: targets[len(targets)-1].URL, InKeyOrder: current.InKeyOrder,
	}, nil
}

func (s *Sweep) targetsOfOrigin(
	ctx context.Context,
	root string,
	after string,
) ([]documentstore.LinkTarget, error) {
	targets, err := s.targets.LinkTargetsAfter(ctx, after, targetsPerVisit)
	if err != nil {
		return nil, fmt.Errorf("read targets of origin: %w", err)
	}
	if end := slices.IndexFunc(targets, func(target documentstore.LinkTarget) bool {
		return !strings.HasPrefix(target.URL, root)
	}); end >= 0 {
		targets = targets[:end]
	}

	return targets, nil
}

func (s *Sweep) crawled(ctx context.Context, page string) (bool, error) {
	document, found, err := s.pages.Document(ctx, page)
	if errors.Is(err, vault.ErrCorruptValue) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read stored page: %w", err)
	}

	return found && !document.FetchedAt.IsZero(), nil
}

func followedTargets(targets []documentstore.LinkTarget, inKeyOrder bool) []string {
	var fromOtherHosts, fromOwnHost []string
	for _, target := range targets {
		host := hostOf(target.URL)
		switch {
		case !inKeyOrder && slices.ContainsFunc(target.Links, func(link documentstore.AnchorText) bool {
			return !link.NoFollow && hostOf(link.URL) != host
		}):
			fromOtherHosts = append(fromOtherHosts, target.URL)
		case slices.ContainsFunc(target.Links, func(link documentstore.AnchorText) bool {
			return !link.NoFollow
		}):
			fromOwnHost = append(fromOwnHost, target.URL)
		}
	}

	return append(fromOtherHosts, fromOwnHost...)
}

func hostOf(page string) string {
	_, host, _ := strings.Cut(originOf(page), "://")

	return host
}
