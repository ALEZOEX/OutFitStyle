package services

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"outfitstyle/server/internal/core/application/repositories"
	"outfitstyle/server/internal/core/domain"
	"outfitstyle/server/internal/infrastructure/external"
)

type savedRecommendationRepo struct {
	repositories.RecommendationRepository
	saved *domain.RecommendationRecord
}

func (r savedRecommendationRepo) Create(context.Context, *domain.RecommendationRecord, []repositories.RecommendationItemCreate) (domain.ID, error) {
	return r.saved.ID, nil
}

func (r savedRecommendationRepo) CreateWithSession(context.Context, *repositories.RecommendationSession, *domain.RecommendationRecord, []repositories.RecommendationItemCreate) (domain.ID, error) {
	return r.saved.ID, nil
}

func (r savedRecommendationRepo) GetByUserAndID(_ context.Context, userID, id domain.ID) (*domain.RecommendationRecord, error) {
	if r.saved.UserID != userID || r.saved.ID != id {
		return nil, nil
	}
	return r.saved, nil
}

func TestSaveRecommendationReadsStoredRecord(t *testing.T) {
	temp := -3.5
	saved := &domain.RecommendationRecord{
		ID: domain.NewID(), UserID: domain.NewID(), CreatedAt: time.Now().UTC(),
		Temperature: &temp, Weather: &domain.WeatherData{WeatherMain: "Snow"},
		Items: []domain.RecommendationItem{{Name: "Куртка"}},
	}
	svc := RecommendationService{recRepo: savedRecommendationRepo{saved: saved}}
	for _, session := range []*repositories.RecommendationSession{nil, {UserID: saved.UserID}} {
		draft := &domain.RecommendationRecord{UserID: saved.UserID, ID: domain.NewID()}
		rec, err := svc.saveRecommendation(context.Background(), session, draft,
			[]repositories.RecommendationItemCreate{{ClothingItemID: domain.NewID()}})
		require.NoError(t, err)
		require.Same(t, saved, rec)
		body, err := json.Marshal(rec)
		require.NoError(t, err)
		var data map[string]any
		require.NoError(t, json.Unmarshal(body, &data))
		require.Equal(t, saved.ID.String(), data["id"])
		require.Equal(t, saved.CreatedAt.Format(time.RFC3339), data["created_at"])
		require.Equal(t, []any{"Куртка"}, data["recommended_items"])
		require.Equal(t, temp, data["temperature"])
		require.Equal(t, "Snow", data["weather_condition"])
	}
}

func TestLimitRankCandidatesPreservesCategories(t *testing.T) {
	var candidates []external.TZMLCandidate
	for i := 0; i < 140; i++ {
		candidates = append(candidates, external.TZMLCandidate{ID: domain.NewID(), Category: "upper"})
	}
	shoes := external.TZMLCandidate{ID: domain.NewID(), Category: "footwear"}
	own := external.TZMLCandidate{ID: domain.NewID(), Category: "upper", SourcePriority: 3}
	got := limitRankCandidates(append(candidates, shoes, own))
	require.Len(t, got, 100)
	require.Contains(t, got, shoes)
	require.Contains(t, got, own)
}

func TestAvailableRankingsRejectsStaleItems(t *testing.T) {
	id := domain.NewID()
	raw := map[string][]external.TZMLRankedItem{
		"lower": {{ID: domain.NewID()}, {ID: id}},
		"upper": {{ID: id}},
	}
	got := availableRankings(raw, map[domain.ID]string{id: "lower"})
	require.Len(t, got, 1)
	require.Len(t, got["lower"], 1)
	require.Equal(t, id, got["lower"][0].ID)
}
