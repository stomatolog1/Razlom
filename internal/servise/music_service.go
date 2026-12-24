package servise

import (
	"context"
	"encoding/json"
	"example/mymodule/internal/model"
	"example/mymodule/internal/repository"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dhowden/tag"
)

type MusicService struct {
	repo    *repository.MusicRepository
	appKey  string
	userKey string
	client  *http.Client
}

func NewMusicService(repo *repository.MusicRepository, acoustIDKeys ...string) *MusicService {
	appKey := os.Getenv("ACOUSTID_APP_KEY")
	userKey := os.Getenv("ACOUSTID_USER_KEY")
	if len(acoustIDKeys) > 0 {
		appKey = acoustIDKeys[0]
	}
	if len(acoustIDKeys) > 1 {
		userKey = acoustIDKeys[1]
	}
	return &MusicService{
		repo:    repo,
		appKey:  appKey,
		userKey: userKey,
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (s *MusicService) CreateMusic(req model.NewMusicRequest, userID uint, path string) (*model.Music, error) {
	music := &model.Music{
		Name:        req.Name,
		Artist:      req.Artist,
		Username:    int(userID),
		Genre:       req.Genre,
		PathToMusic: path,
	}

	if err := s.repo.Create(music); err != nil {
		return nil, err
	}

	return music, nil
}

func (s *MusicService) GetAll() ([]model.Music, error) {
	return s.repo.GetAll()
}

func (s *MusicService) GetAllByUser(UserID uint) ([]model.Music, error) {
	return s.repo.GetAllByUser(UserID)
}

func (s *MusicService) GetAllByGenre(Genre string) ([]model.Music, error) {
	return s.repo.GetAllByGenre(Genre)
}

func (s *MusicService) ParseMusic(musicPath string) (model.NewMusicRequest, error) {
	file, err := os.Open(musicPath)
	if err != nil {
		return model.NewMusicRequest{}, fmt.Errorf("open music file: %w", err)
	}
	defer file.Close()

	temp, err := tag.ReadFrom(file)
	metadata := model.NewMusicRequest{}
	if err == nil {
		metadata = model.NewMusicRequest{
			Name:   strings.TrimSpace(temp.Title()),
			Artist: strings.TrimSpace(temp.Artist()),
			Genre:  strings.TrimSpace(temp.Genre()),
		}
	}

	if !missingMetadata(metadata) {
		return metadata, nil
	}

	if s.appKey == "" {
		if err != nil {
			return metadata, fmt.Errorf("read music tags: %w", err)
		}
		return metadata, fmt.Errorf("AcoustID application key is not configured")
	}

	fingerprint, duration, err := createFingerprint(musicPath)
	if err != nil {
		return metadata, fmt.Errorf("create audio fingerprint: %w", err)
	}

	apiMetadata, err := s.lookupAcoustID(
		context.Background(),
		fingerprint,
		duration,
		strings.TrimSpace(metadata.Genre) == "",
	)
	if err != nil {
		return metadata, err
	}
	if strings.TrimSpace(metadata.Name) == "" {
		metadata.Name = apiMetadata.Name
	}
	if strings.TrimSpace(metadata.Artist) == "" {
		metadata.Artist = apiMetadata.Artist
	}
	if strings.TrimSpace(metadata.Genre) == "" {
		metadata.Genre = apiMetadata.Genre
	}
	return metadata, nil
}

func missingMetadata(metadata model.NewMusicRequest) bool {
	return strings.TrimSpace(metadata.Name) == "" ||
		strings.TrimSpace(metadata.Artist) == "" ||
		strings.TrimSpace(metadata.Genre) == ""
}

type acoustIDResponse struct {
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
	Results []struct {
		Recordings []struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Artists []struct {
				Name string `json:"name"`
			} `json:"artists"`
		} `json:"recordings"`
	} `json:"results"`
}

type musicBrainzGenreResponse struct {
	Genres []struct {
		Name string `json:"name"`
	} `json:"genres"`
}

func createFingerprint(musicPath string) (string, int, error) {
	fpcalcPath, err := exec.LookPath("fpcalc")
	if err != nil {
		if os.Getenv("FPCALC_PATH") != "" {
			fpcalcPath = os.Getenv("FPCALC_PATH")
		} else {
			return "", 0, fmt.Errorf("fpcalc not found")
		}
	}

	output, err := exec.Command(fpcalcPath, "-json", filepath.Clean(musicPath)).Output()
	if err != nil {
		return "", 0, fmt.Errorf("run fpcalc: %w", err)
	}
	fingerprint, duration, err := decodeFingerprintOutput(output)
	if err != nil {
		return "", 0, err
	}
	return fingerprint, duration, nil
}

func decodeFingerprintOutput(output []byte) (string, int, error) {
	var result struct {
		Duration    float64 `json:"duration"`
		Fingerprint string  `json:"fingerprint"`
	}
	if err := json.Unmarshal(output, &result); err != nil {
		return "", 0, fmt.Errorf("decode fpcalc output: %w", err)
	}
	if strings.TrimSpace(result.Fingerprint) == "" || result.Duration <= 0 {
		return "", 0, fmt.Errorf("fpcalc returned an empty fingerprint or duration")
	}
	if result.Duration > float64(^uint(0)>>1) {
		return "", 0, fmt.Errorf("fpcalc returned an invalid duration")
	}
	duration := int(result.Duration + 0.5)
	if duration == 0 {
		return "", 0, fmt.Errorf("fpcalc returned an empty fingerprint or duration")
	}
	return result.Fingerprint, duration, nil
}

func (s *MusicService) lookupAcoustID(ctx context.Context, fingerprint string, duration int, needGenre bool) (model.NewMusicRequest, error) {
	values := url.Values{}
	values.Set("fingerprint", fingerprint)
	values.Set("duration", strconv.Itoa(duration))
	values.Set("meta", "recordings")

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		"https://api.acoustid.org/v2/lookup",
		strings.NewReader(values.Encode()),
	)
	if err != nil {
		return model.NewMusicRequest{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Acoustid-App-Key", s.appKey)
	if s.userKey != "" {
		req.Header.Set("Acoustid-User-Key", s.userKey)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return model.NewMusicRequest{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return model.NewMusicRequest{}, fmt.Errorf("AcoustID returned HTTP %d", resp.StatusCode)
	}

	var response acoustIDResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return model.NewMusicRequest{}, err
	}
	if response.Status != "ok" {
		if response.Error != nil && response.Error.Message != "" {
			return model.NewMusicRequest{}, fmt.Errorf("AcoustID: %s", response.Error.Message)
		}
		return model.NewMusicRequest{}, fmt.Errorf("AcoustID lookup failed")
	}

	for _, result := range response.Results {
		for _, recording := range result.Recordings {
			metadata := model.NewMusicRequest{
				Name: strings.TrimSpace(recording.Title),
			}
			if len(recording.Artists) > 0 {
				metadata.Artist = strings.TrimSpace(recording.Artists[0].Name)
			}
			if needGenre && recording.ID != "" {
				genre, err := s.lookupMusicBrainzGenre(ctx, recording.ID)
				if err != nil {
					return model.NewMusicRequest{}, err
				}
				metadata.Genre = genre
			}
			if metadata.Name != "" || metadata.Artist != "" || metadata.Genre != "" {
				return metadata, nil
			}
		}
	}
	return model.NewMusicRequest{}, nil
}

func (s *MusicService) lookupMusicBrainzGenre(ctx context.Context, recordingID string) (string, error) {
	requestURL := "https://musicbrainz.org/ws/2/recording/" +
		url.PathEscape(recordingID) + "?inc=genres&fmt=json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Razlom/1.0 (https://github.com/stomatolog1/Razlom)")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("look up music genre: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("MusicBrainz returned HTTP %d", resp.StatusCode)
	}

	var response musicBrainzGenreResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return "", fmt.Errorf("decode MusicBrainz response: %w", err)
	}
	for _, genre := range response.Genres {
		if name := strings.TrimSpace(genre.Name); name != "" {
			return name, nil
		}
	}
	return "", nil
}
