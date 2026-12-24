package pg

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pkg/errors"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"outfitstyle/server/internal/core/application/repositories"
	"outfitstyle/server/internal/core/domain"
	"outfitstyle/server/internal/infrastructure/cache"
)

type RecommendationRepository struct {
	db    *pgxpool.Pool
	cache *cache.RepositoryCache
}

func NewRecommendationRepository(db *pgxpool.Pool, redisClient *redis.Client, logger interface{}) *RecommendationRepository {
	var zapLogger *zap.Logger
	if l, ok := logger.(*zap.Logger); ok {
		zapLogger = l
	} else {
		// Create a default logger if the passed logger is not a zap logger
		zapLogger = zap.NewNop()
	}

	return &RecommendationRepository{
		db:    db,
		cache: cache.NewRepositoryCache(redisClient, zapLogger),
	}
}

func (r *RecommendationRepository) Create(ctx context.Context, rec *domain.RecommendationRecord, items []repositories.RecommendationItemCreate) (domain.ID, error) {
	// Реализация осталась прежней
	return r.createWithSessionInternal(ctx, nil, rec, items)
}

func (r *RecommendationRepository) CreateWithSession(ctx context.Context, session *repositories.RecommendationSession, rec *domain.RecommendationRecord, items []repositories.RecommendationItemCreate) (domain.ID, error) {
	return r.createWithSessionInternal(ctx, session, rec, items)
}

func (r *RecommendationRepository) createWithSessionInternal(ctx context.Context, session *repositories.RecommendationSession, rec *domain.RecommendationRecord, items []repositories.RecommendationItemCreate) (domain.ID, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.NilID, fmt.Errorf("failed to begin transaction: %w", err)
	}

	defer tx.Rollback(ctx)

	// Создаем сессию, если она передана
	var sessionID *uuid.UUID
	if session != nil {
		sessionUUID := uuid.New()
		sessionID = &sessionUUID

		weatherData := session.WeatherData
		if weatherData == nil {
			weatherData = []byte("{}")
		}

		userPrefs := session.UserPreferences
		if userPrefs == nil {
			userPrefs = []byte("{}")
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO recommendation_sessions (
				id, user_id, context_hash, model_version, weather_data, user_preferences
			) VALUES ($1, $2, $3, $4, $5, $6)
		`, sessionID, session.UserID, session.ContextHash, session.ModelVersion, weatherData, userPrefs)
		if err != nil {
			return domain.NilID, fmt.Errorf("failed to insert recommendation session: %w", err)
		}
	}

	recID := domain.NewID()
	weatherJSON := rec.WeatherData
	if len(weatherJSON) == 0 && rec.Weather != nil {
		weatherJSON, err = json.Marshal(rec.Weather)
		if err != nil {
			return domain.NilID, errors.Wrap(err, "encode recommendation weather")
		}
	}
	var weather struct {
		Location    string   `json:"location"`
		Temperature *float64 `json:"temperature"`
	}
	if len(weatherJSON) > 0 {
		if err := json.Unmarshal(weatherJSON, &weather); err != nil {
			return domain.NilID, errors.Wrap(err, "decode recommendation weather")
		}
	}
	city := weather.Location
	if rec.City != nil {
		city = *rec.City
	}
	if rec.Temperature != nil {
		weather.Temperature = rec.Temperature
	}
	algorithm := "default"
	if rec.ModelVersion != nil {
		algorithm = *rec.ModelVersion
	}
	mlPowered := algorithm != "default" && algorithm != "regen-quick" && !strings.HasPrefix(algorithm, "fallback")
	if rec.MLPowered != nil {
		mlPowered = *rec.MLPowered
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO recommendations (
			id, user_id, city, temperature, weather, outfit_score, ml_powered, algorithm,
			location, latitude, longitude, occasion, requested_style, requested_formality
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`, recID, rec.UserID, city, weather.Temperature, weatherJSON, rec.TotalScore,
		mlPowered, algorithm, rec.Location, rec.Latitude, rec.Longitude,
		rec.Occasion, rec.RequestedStyle, rec.RequestedFormality)
	if err != nil {
		return domain.NilID, fmt.Errorf("failed to insert recommendation: %w", err)
	}

	// Insert recommendation items
	for i, item := range items {
		var score *float64
		if item.Score != nil {
			score = item.Score
		}

		rank := i + 1 // Устанавливаем ранг на основе порядка в массиве

		_, err = tx.Exec(ctx, `
			INSERT INTO recommendation_items (
				id, recommendation_id, clothing_item_id, category, source, is_from_wardrobe, alternatives_json, session_id, score, rank
			) VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (recommendation_id, clothing_item_id)
			DO UPDATE SET
				category = EXCLUDED.category,
				source = EXCLUDED.source,
				is_from_wardrobe = EXCLUDED.is_from_wardrobe,
				alternatives_json = EXCLUDED.alternatives_json,
				session_id = EXCLUDED.session_id,
				score = EXCLUDED.score,
				rank = EXCLUDED.rank
		`,
			recID, item.ClothingItemID, item.Category, item.Source, item.IsFromWardrobe, item.AlternativesJSON, sessionID, score, rank)
		if err != nil {
			return domain.NilID, fmt.Errorf("failed to insert recommendation item: %w", err)
		}
	}

	// Update user stats
	_, err = tx.Exec(ctx, `
		INSERT INTO user_stats (user_id, total_recommendations, last_active)
		VALUES ($1, 1, NOW())
		ON CONFLICT (user_id)
		DO UPDATE SET
			total_recommendations = user_stats.total_recommendations + 1,
			last_active = NOW()
	`, rec.UserID)
	if err != nil {
		return domain.NilID, fmt.Errorf("failed to update user stats: %w", err)
	}

	// Commit transaction
	if err = tx.Commit(ctx); err != nil {
		return domain.NilID, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return recID, nil
}

func (r *RecommendationRepository) CreateRecommendation(ctx context.Context, rec *domain.RecommendationResponse) (*domain.RecommendationResponse, error) {
	query := `
		INSERT INTO recommendations (
			id, user_id, city, weather, outfit, created_at, source, score, outfit_score, algorithm, items, location, temperature, feels_like, wind_speed, min_temp, max_temp, will_rain, will_snow, humidity, timestamp, ml_powered
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
	`

	id := domain.NewID()
	now := time.Now()

	weatherJSON, err := json.Marshal(rec.Weather)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal weather data")
	}

	outfitJSON, err := json.Marshal(rec.Outfit)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal outfit data")
	}

	itemsJSON, err := json.Marshal(rec.Items)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal items data")
	}

	_, err = r.db.Exec(ctx, query,
		id,
		rec.UserID,
		rec.City,
		weatherJSON,
		outfitJSON,
		now,
		rec.Source,
		rec.Score,
		rec.OutfitScore,
		rec.Algorithm,
		itemsJSON,
		rec.Location,
		rec.Temperature,
		rec.FeelsLike,
		rec.WindSpeed,
		rec.MinTemp,
		rec.MaxTemp,
		rec.WillRain,
		rec.WillSnow,
		rec.Humidity,
		rec.Timestamp,
		rec.MLPowered,
	)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create recommendation")
	}

	rec.ID = id
	rec.CreatedAt = now

	return rec, nil
}

func (r *RecommendationRepository) GetByID(ctx context.Context, id domain.ID) (*domain.RecommendationRecord, error) {
	cacheKey := r.cache.GenerateKey("recommendation:id", id)

	var cachedRec domain.RecommendationRecord
	err := r.cache.Get(ctx, cacheKey, &cachedRec)
	if err == nil && cachedRec.ID != domain.NilID {
		// Return cached recommendation if found
		return &cachedRec, nil
	}

	query := `
		SELECT
			id, user_id, city, weather, outfit, created_at, source, score, outfit_score, algorithm, items, location, temperature, feels_like, wind_speed, min_temp, max_temp, will_rain, will_snow, humidity, timestamp, ml_powered
		FROM recommendations
		WHERE id = $1
	`

	var rec domain.RecommendationRecord
	var weatherJSON []byte
	var outfitJSON []byte
	var itemsJSON []byte
	var createdAt time.Time
	var timestamp *time.Time

	err = r.db.QueryRow(ctx, query, id).Scan(
		&rec.ID,
		&rec.UserID,
		&rec.City,
		&weatherJSON,
		&outfitJSON,
		&createdAt,
		&rec.Source,
		&rec.Score,
		&rec.OutfitScore,
		&rec.Algorithm,
		&itemsJSON,
		&rec.Location,
		&rec.Temperature,
		&rec.FeelsLike,
		&rec.WindSpeed,
		&rec.MinTemp,
		&rec.MaxTemp,
		&rec.WillRain,
		&rec.WillSnow,
		&rec.Humidity,
		&timestamp,
		&rec.MLPowered,
	)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, errors.Wrap(err, "failed to get recommendation by ID")
	}

	// Parse JSON fields
	if len(weatherJSON) > 0 {
		err = json.Unmarshal(weatherJSON, &rec.Weather)
		if err != nil {
			return nil, errors.Wrap(err, "failed to unmarshal weather data")
		}
	}

	if len(outfitJSON) > 0 {
		err = json.Unmarshal(outfitJSON, &rec.Outfit)
		if err != nil {
			return nil, errors.Wrap(err, "failed to unmarshal outfit data")
		}
	}

	if len(itemsJSON) > 0 {
		err = json.Unmarshal(itemsJSON, &rec.Items)
		if err != nil {
			return nil, errors.Wrap(err, "failed to unmarshal items data")
		}
	}

	rec.CreatedAt = createdAt
	if timestamp != nil {
		rec.Timestamp = timestamp
	}

	// Cache the result
	go func() {
		// Use background context to avoid cancellation issues
		bgCtx := context.Background()
		_ = r.cache.Set(bgCtx, cacheKey, &rec, 10*time.Minute)
	}()

	return &rec, nil
}

// Read normalized items in rank order, retaining the JSON fallback for older records.
const recommendationSelect = `
	SELECT r.id, r.user_id, r.created_at, r.city, r.location, r.latitude, r.longitude,
		r.occasion, r.requested_style, r.requested_formality, r.weather, r.temperature,
		r.source, r.score, r.outfit_score, COALESCE(r.algorithm, r.algorithm_used), r.ml_powered,
		r.feels_like, r.wind_speed, r.min_temp, r.max_temp, r.will_rain, r.will_snow,
		r.humidity, r.timestamp, r.outfit, f.id IS NOT NULL, ur.rating,
		COALESCE((
			SELECT jsonb_agg(jsonb_build_object(
				'id', ri.id, 'clothing_item_id', ri.clothing_item_id,
				'name', COALESCE(ci.name, ri.name), 'category', ri.category, 'score', ri.score
			) ORDER BY ri.rank, ri.position, ri.id)
			FROM recommendation_items ri
			LEFT JOIN clothing_items ci ON ci.id = ri.clothing_item_id
			WHERE ri.recommendation_id = r.id
		), r.items)
`

const recommendationFrom = `
	FROM recommendations r
	LEFT JOIN user_favorites f ON f.recommendation_id = r.id AND f.user_id = r.user_id
	LEFT JOIN user_ratings ur ON ur.recommendation_id = r.id AND ur.user_id = r.user_id
	WHERE r.user_id = $1`

func scanRecommendation(row pgx.Row) (*domain.RecommendationRecord, error) {
	var rec domain.RecommendationRecord
	err := row.Scan(
		&rec.ID, &rec.UserID, &rec.CreatedAt, &rec.City, &rec.Location, &rec.Latitude, &rec.Longitude,
		&rec.Occasion, &rec.RequestedStyle, &rec.RequestedFormality, &rec.WeatherData, &rec.Temperature,
		&rec.Source, &rec.Score, &rec.OutfitScore, &rec.Algorithm, &rec.MLPowered,
		&rec.FeelsLike, &rec.WindSpeed, &rec.MinTemp, &rec.MaxTemp, &rec.WillRain, &rec.WillSnow,
		&rec.Humidity, &rec.Timestamp, &rec.Outfit, &rec.IsFavorite, &rec.UserRating, &rec.Items,
	)
	if err != nil {
		return nil, err
	}
	if len(rec.WeatherData) > 0 {
		if err := json.Unmarshal(rec.WeatherData, &rec.Weather); err != nil {
			return nil, errors.Wrap(err, "decode recommendation weather")
		}
	}
	if len(rec.Items) == 0 {
		rec.Items = rec.Outfit
	}
	return &rec, nil
}

func (r *RecommendationRepository) GetByUserAndID(ctx context.Context, userID, id domain.ID) (*domain.RecommendationRecord, error) {
	query := recommendationSelect + recommendationFrom + " AND r.id = $2"
	rec, err := scanRecommendation(r.db.QueryRow(ctx, query, userID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return rec, errors.Wrap(err, "get recommendation by user and ID")
}

func (r *RecommendationRepository) GetByUser(ctx context.Context, userID domain.ID, limit, offset int) ([]domain.Recommendation, error) {
	query := `
		SELECT
			id, user_id, city, weather, outfit, created_at, source, score, outfit_score, algorithm, items, location, temperature, feels_like, wind_speed, min_temp, max_temp, will_rain, will_snow, humidity, timestamp, ml_powered
		FROM recommendations
		WHERE user_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`

	rows, err := r.db.Query(ctx, query, userID, limit, offset)
	if err != nil {
		return nil, errors.Wrap(err, "failed to query recommendations by user")
	}
	defer rows.Close()

	var recommendations []domain.Recommendation
	for rows.Next() {
		var rec domain.Recommendation
		var weatherJSON []byte
		var outfitJSON []byte
		var itemsJSON []byte
		var createdAt time.Time
		var timestamp *time.Time

		err := rows.Scan(
			&rec.ID,
			&rec.UserID,
			&rec.City,
			&weatherJSON,
			&outfitJSON,
			&createdAt,
			&rec.Source,
			&rec.Score,
			&rec.OutfitScore,
			&rec.Algorithm,
			&itemsJSON,
			&rec.Location,
			&rec.Temperature,
			&rec.FeelsLike,
			&rec.WindSpeed,
			&rec.MinTemp,
			&rec.MaxTemp,
			&rec.WillRain,
			&rec.WillSnow,
			&rec.Humidity,
			&timestamp,
			&rec.MLPowered,
		)
		if err != nil {
			return nil, errors.Wrap(err, "failed to scan recommendation")
		}

		// Parse JSON fields
		if len(weatherJSON) > 0 {
			err = json.Unmarshal(weatherJSON, &rec.Weather)
			if err != nil {
				return nil, errors.Wrap(err, "failed to unmarshal weather data")
			}
		}

		if len(outfitJSON) > 0 {
			err = json.Unmarshal(outfitJSON, &rec.Outfit)
			if err != nil {
				return nil, errors.Wrap(err, "failed to unmarshal outfit data")
			}
		}

		if len(itemsJSON) > 0 {
			err = json.Unmarshal(itemsJSON, &rec.Items)
			if err != nil {
				return nil, errors.Wrap(err, "failed to unmarshal items data")
			}
		}

		rec.CreatedAt = createdAt
		if timestamp != nil {
			rec.Timestamp = timestamp
		}

		recommendations = append(recommendations, rec)
	}

	return recommendations, nil
}

func (r *RecommendationRepository) GetByUserAndDateRange(ctx context.Context, userID domain.ID, from, to *string) ([]domain.Recommendation, error) {
	query := `
		SELECT
			id, user_id, city, weather, outfit, created_at, source, score, outfit_score, algorithm, items, location, temperature, feels_like, wind_speed, min_temp, max_temp, will_rain, will_snow, humidity, timestamp, ml_powered
		FROM recommendations
		WHERE user_id = $1
	`
	args := []interface{}{userID}
	argIndex := 2

	if from != nil {
		query += fmt.Sprintf(" AND created_at >= $%d", argIndex)
		args = append(args, *from)
		argIndex++
	}

	if to != nil {
		query += fmt.Sprintf(" AND created_at <= $%d", argIndex)
		args = append(args, *to)
	}

	query += " ORDER BY created_at DESC"

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, errors.Wrap(err, "failed to query recommendations by user and date range")
	}
	defer rows.Close()

	var recommendations []domain.Recommendation
	for rows.Next() {
		var rec domain.Recommendation
		var weatherJSON []byte
		var outfitJSON []byte
		var itemsJSON []byte
		var createdAt time.Time
		var timestamp *time.Time

		err := rows.Scan(
			&rec.ID,
			&rec.UserID,
			&rec.City,
			&weatherJSON,
			&outfitJSON,
			&createdAt,
			&rec.Source,
			&rec.Score,
			&rec.OutfitScore,
			&rec.Algorithm,
			&itemsJSON,
			&rec.Location,
			&rec.Temperature,
			&rec.FeelsLike,
			&rec.WindSpeed,
			&rec.MinTemp,
			&rec.MaxTemp,
			&rec.WillRain,
			&rec.WillSnow,
			&rec.Humidity,
			&timestamp,
			&rec.MLPowered,
		)
		if err != nil {
			return nil, errors.Wrap(err, "failed to scan recommendation")
		}

		// Parse JSON fields
		if len(weatherJSON) > 0 {
			err = json.Unmarshal(weatherJSON, &rec.Weather)
			if err != nil {
				return nil, errors.Wrap(err, "failed to unmarshal weather data")
			}
		}

		if len(outfitJSON) > 0 {
			err = json.Unmarshal(outfitJSON, &rec.Outfit)
			if err != nil {
				return nil, errors.Wrap(err, "failed to unmarshal outfit data")
			}
		}

		if len(itemsJSON) > 0 {
			err = json.Unmarshal(itemsJSON, &rec.Items)
			if err != nil {
				return nil, errors.Wrap(err, "failed to unmarshal items data")
			}
		}

		rec.CreatedAt = createdAt
		if timestamp != nil {
			rec.Timestamp = timestamp
		}

		recommendations = append(recommendations, rec)
	}

	return recommendations, nil
}

func (r *RecommendationRepository) Update(ctx context.Context, rec *domain.Recommendation) error {
	query := `
		UPDATE recommendations
		SET city = $1, weather = $2, outfit = $3, source = $4, score = $5, outfit_score = $6, algorithm = $7, items = $8, location = $9, temperature = $10, feels_like = $11, wind_speed = $12, min_temp = $13, max_temp = $14, will_rain = $15, will_snow = $16, humidity = $17, timestamp = $18, ml_powered = $19, updated_at = $20
		WHERE id = $21
	`

	weatherJSON, err := json.Marshal(rec.Weather)
	if err != nil {
		return errors.Wrap(err, "failed to marshal weather data")
	}

	outfitJSON, err := json.Marshal(rec.Outfit)
	if err != nil {
		return errors.Wrap(err, "failed to marshal outfit data")
	}

	itemsJSON, err := json.Marshal(rec.Items)
	if err != nil {
		return errors.Wrap(err, "failed to marshal items data")
	}

	_, err = r.db.Exec(ctx, query,
		rec.City,
		weatherJSON,
		outfitJSON,
		rec.Source,
		rec.Score,
		rec.OutfitScore,
		rec.Algorithm,
		itemsJSON,
		rec.Location,
		rec.Temperature,
		rec.FeelsLike,
		rec.WindSpeed,
		rec.MinTemp,
		rec.MaxTemp,
		rec.WillRain,
		rec.WillSnow,
		rec.Humidity,
		rec.Timestamp,
		rec.MLPowered,
		time.Now(),
		rec.ID,
	)
	if err != nil {
		return errors.Wrap(err, "failed to update recommendation")
	}

	return nil
}

func (r *RecommendationRepository) Delete(ctx context.Context, id domain.ID) error {
	query := `DELETE FROM recommendations WHERE id = $1`

	_, err := r.db.Exec(ctx, query, id)
	if err != nil {
		return errors.Wrap(err, "failed to delete recommendation")
	}

	return nil
}

// DeleteByUserAndID deletes a recommendation by its ID and verifies it belongs to the user
func (r *RecommendationRepository) DeleteByUserAndID(ctx context.Context, userID, id domain.ID) error {
	query := `DELETE FROM recommendations WHERE user_id = $1 AND id = $2`

	tag, err := r.db.Exec(ctx, query, userID, id)
	if err != nil {
		return errors.Wrap(err, "failed to delete recommendation by user and ID")
	}

	if tag.RowsAffected() == 0 {
		return errors.New("no recommendation found with the given ID for this user")
	}

	return nil
}

func (r *RecommendationRepository) GetItemRows(ctx context.Context, recommendationID domain.ID) ([]repositories.RecommendationItemRow, error) {
	query := `
		SELECT
			id, recommendation_id, clothing_item_id, COALESCE(score, 0), COALESCE(category, ''), created_at,
			COALESCE(source, ''), COALESCE(is_from_wardrobe, false), alternatives_json
		FROM recommendation_items
		WHERE recommendation_id = $1
		ORDER BY created_at DESC
	`

	rows, err := r.db.Query(ctx, query, recommendationID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to query recommendation item rows")
	}
	defer rows.Close()

	var items []repositories.RecommendationItemRow
	for rows.Next() {
		var item repositories.RecommendationItemRow
		var createdAt time.Time

		err := rows.Scan(
			&item.ID,
			&item.RecommendationID,
			&item.ClothingItemID,
			&item.Score,
			&item.Category,
			&createdAt,
			&item.Source, &item.IsFromWardrobe, &item.AlternativesJSON,
		)
		if err != nil {
			return nil, errors.Wrap(err, "failed to scan recommendation item row")
		}

		item.CreatedAt = createdAt
		items = append(items, item)
	}

	return items, rows.Err()
}

func (r *RecommendationRepository) SetRating(ctx context.Context, userID, recommendationID domain.ID, rating int, thermalFeedback *string, feedback *string) (bool, error) {
	tag, err := r.db.Exec(ctx, `
		INSERT INTO user_ratings (user_id, recommendation_id, rating, thermal_feedback, feedback, updated_at)
		SELECT user_id, id, $3, $4, $5, now() FROM recommendations WHERE user_id = $1 AND id = $2
		ON CONFLICT (user_id, recommendation_id) DO UPDATE SET
			rating = EXCLUDED.rating, thermal_feedback = EXCLUDED.thermal_feedback,
			feedback = EXCLUDED.feedback, updated_at = now()
	`, userID, recommendationID, rating, thermalFeedback, feedback)
	if err != nil {
		return false, errors.Wrap(err, "rate recommendation")
	}
	if tag.RowsAffected() == 0 {
		return false, repositories.ErrNotFound
	}
	return true, nil
}

func (r *RecommendationRepository) SetFavorite(ctx context.Context, userID, recommendationID domain.ID, isFavorite bool) error {
	if !isFavorite {
		_, err := r.db.Exec(ctx, `DELETE FROM user_favorites WHERE user_id = $1 AND recommendation_id = $2`, userID, recommendationID)
		return errors.Wrap(err, "remove favorite recommendation")
	}
	_, err := r.db.Exec(ctx, `
		INSERT INTO user_favorites (user_id, recommendation_id)
		SELECT user_id, id FROM recommendations WHERE user_id = $1 AND id = $2
		ON CONFLICT (user_id, recommendation_id) DO NOTHING
	`, userID, recommendationID)
	return errors.Wrap(err, "add favorite recommendation")
}

func (r *RecommendationRepository) ListFavorites(ctx context.Context, userID domain.ID, limit int) ([]domain.RecommendationRecord, error) {
	favorite := true
	recs, _, err := r.ListByUser(ctx, userID, domain.RecommendationListQuery{Page: 1, Limit: limit, IsFavorite: &favorite})
	return recs, err
}

func (r *RecommendationRepository) ListByUser(ctx context.Context, userID domain.ID, q domain.RecommendationListQuery) ([]domain.RecommendationRecord, int, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.Limit < 1 {
		q.Limit = 20
	}
	filter := recommendationFrom
	args := []any{userID}
	add := func(condition string, value any) {
		args = append(args, value)
		filter += fmt.Sprintf(" AND "+condition, len(args))
	}
	if q.FromDate != nil {
		add("r.created_at >= $%d", *q.FromDate)
	}
	if q.ToDate != nil {
		add("r.created_at <= $%d", *q.ToDate)
	}
	if q.Occasion != nil {
		add("r.occasion = $%d", *q.Occasion)
	}
	if q.MinRating != nil {
		add("ur.rating >= $%d", *q.MinRating)
	}
	if q.IsFavorite != nil {
		add("(f.id IS NOT NULL) = $%d", *q.IsFavorite)
	}

	var total int
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*)"+filter, args...).Scan(&total); err != nil {
		return nil, 0, errors.Wrap(err, "count recommendations")
	}
	query := recommendationSelect + filter + fmt.Sprintf(
		" ORDER BY r.created_at DESC, r.id LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	args = append(args, q.Limit, (q.Page-1)*q.Limit)
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, errors.Wrap(err, "list recommendations")
	}
	defer rows.Close()

	recs := []domain.RecommendationRecord{}
	for rows.Next() {
		rec, err := scanRecommendation(rows)
		if err != nil {
			return nil, 0, errors.Wrap(err, "scan recommendation")
		}
		recs = append(recs, *rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, errors.Wrap(err, "read recommendations")
	}
	return recs, total, nil
}

func (r *RecommendationRepository) CreateSession(ctx context.Context, session *repositories.RecommendationSession) (domain.ID, error) {
	sessionID := domain.NewID()

	weatherData := session.WeatherData
	if weatherData == nil {
		weatherData = []byte("{}")
	}

	userPrefs := session.UserPreferences
	if userPrefs == nil {
		userPrefs = []byte("{}")
	}

	_, err := r.db.Exec(ctx, `
		INSERT INTO recommendation_sessions (
			id, user_id, context_hash, model_version, weather_data, user_preferences
		) VALUES ($1, $2, $3, $4, $5, $6)
	`, sessionID, session.UserID, session.ContextHash, session.ModelVersion, weatherData, userPrefs)
	if err != nil {
		return domain.NilID, fmt.Errorf("failed to insert recommendation session: %w", err)
	}

	return sessionID, nil
}
