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
	repo   *repository.MusicRepository
	appKey string
	client *http.Client
}

func NewMusicService(repo *repository.MusicRepository, appKey string) *MusicService {
	return &MusicService{
		repo:   repo,
		appKey: appKey,
		client: &http.Client{Timeout: 15 * time.Second},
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
			Genre:  "Другое",
		}
	}

	if !missingMetadata(metadata) {
		return metadata, nil
	}

	fingerprint, duration, err := createFingerprint(musicPath)
	if err != nil {
		return metadata, fmt.Errorf("create audio fingerprint: %w", err)
	}

	apiMetadata, err := s.lookupAcoustID(
		context.Background(),
		fingerprint,
		duration,
		metadata.Genre == "",
	)
	if err != nil {
		return metadata, err
	}
		metadata.Name = apiMetadata.Name
		metadata.Artist = apiMetadata.Artist
		metadata.Genre = apiMetadata.Genre
	return metadata, nil
}

func missingMetadata(metadata model.NewMusicRequest) bool {
	return strings.TrimSpace(metadata.Name) == "" ||
		strings.TrimSpace(metadata.Artist) == ""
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
	if strings.TrimSpace(result.Fingerprint) == "" {
		return "", 0, fmt.Errorf("fpcalc returned an empty fingerprint or duration")
	}
	duration := int(result.Duration + 0.5)
	if duration <= 0 {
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

	resp, err := s.client.Do(req)
	if err != nil {
		return model.NewMusicRequest{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return model.NewMusicRequest{}, fmt.Errorf("AcoustID returned HTTP %d", resp.StatusCode)
	}

	var response model.AcoustIDResponse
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

	var response model.MusicBrainzGenreResponse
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
