package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// OperationFeedback reads TestFlight crash feedback (tester comment, device
	// details and the crash log) for the registered bundle from App Store
	// Connect. It checks out no project source, builds nothing and returns only
	// the encrypted report.
	OperationFeedback = "feedback"

	defaultFeedbackLimit = 20
	maxFeedbackLimit     = 200
	maxFeedbackLogText   = 2 * 1024 * 1024
)

// ErrFeedbackFailed reports that App Store Connect could not be read; the
// encrypted report still carries the reason.
var ErrFeedbackFailed = errors.New("reading TestFlight feedback failed; download the encrypted report")

// FeedbackOptions select the registered application and where the private
// report is written before it is encrypted.
type FeedbackOptions struct {
	BundleID  string
	Limit     int
	LogPath   string
	Recipient string
	OutputDir string
}

type feedbackCrashSubmission struct {
	ID         string
	Attributes struct {
		CreatedDate             string `json:"createdDate"`
		Comment                 string `json:"comment"`
		Email                   string `json:"email"`
		DeviceModel             string `json:"deviceModel"`
		OSVersion               string `json:"osVersion"`
		Locale                  string `json:"locale"`
		TimeZone                string `json:"timeZone"`
		Architecture            string `json:"architecture"`
		ConnectionType          string `json:"connectionType"`
		AppUptimeInMilliseconds *int64 `json:"appUptimeInMilliseconds"`
		BatteryPercentage       *int64 `json:"batteryPercentage"`
		DiskBytesAvailable      *int64 `json:"diskBytesAvailable"`
		BuildBundleID           string `json:"buildBundleId"`
	}
	BuildID string
}

type feedbackListResponse struct {
	Data []struct {
		ID            string          `json:"id"`
		Attributes    json.RawMessage `json:"attributes"`
		Relationships struct {
			Build struct {
				Data *struct {
					ID string `json:"id"`
				} `json:"data"`
			} `json:"build"`
		} `json:"relationships"`
	} `json:"data"`
	Included []ascResource `json:"included"`
}

// FetchTestFlightFeedback writes the newest crash submissions of the
// registered bundle, each with its crash log, to the private log and encrypts
// it to the caller. Apple credentials come from the protected environment.
func FetchTestFlightFeedback(ctx context.Context, options *FeedbackOptions) error {
	if options == nil || !bundleIDPattern.MatchString(options.BundleID) || !filepath.IsAbs(options.LogPath) ||
		options.Limit < 0 || options.Limit > maxFeedbackLimit {
		return fmt.Errorf("invalid TestFlight feedback arguments")
	}
	if options.Limit == 0 {
		options.Limit = defaultFeedbackLimit
	}
	keyValue, keyID, issuerID := os.Getenv("ASC_API_KEY_P8"), strings.TrimSpace(os.Getenv("ASC_KEY_ID")), strings.TrimSpace(os.Getenv("ASC_ISSUER_ID"))
	for _, name := range []string{"ASC_API_KEY_P8", "ASC_KEY_ID", "ASC_ISSUER_ID"} {
		_ = os.Unsetenv(name)
	}
	if err := os.MkdirAll(filepath.Dir(options.LogPath), 0700); err != nil {
		return fmt.Errorf("prepare private feedback report")
	}
	logFile, err := os.OpenFile(options.LogPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("prepare private feedback report")
	}
	var fetchErr error
	if keyValue == "" || keyID == "" || issuerID == "" {
		fetchErr = errors.New("missing App Store Connect API credentials")
	} else if api, clientErr := newAppStoreConnectClient(keyID, issuerID, keyValue); clientErr != nil {
		fetchErr = clientErr
	} else {
		fetchErr = writeTestFlightFeedback(ctx, api, options.BundleID, options.Limit, logFile)
	}
	if fetchErr != nil {
		fmt.Fprintf(logFile, "\nERROR: %v\n", fetchErr)
	}
	if err := logFile.Close(); err != nil {
		removePlaintext(options.LogPath)
		return fmt.Errorf("finish private feedback report")
	}
	if err := EncryptArtifacts(options.Recipient, options.LogPath, "", options.OutputDir); err != nil {
		return err
	}
	if fetchErr != nil {
		return ErrFeedbackFailed
	}
	return nil
}

func writeTestFlightFeedback(ctx context.Context, api *appStoreConnectClient, bundleID string, limit int, out io.Writer) error {
	appID, err := findASCApp(ctx, api, bundleID)
	if err != nil {
		return err
	}
	submissions, err := listASCCrashSubmissions(ctx, api, appID, limit)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "TestFlight crash feedback for %s: %d newest submission(s)\n", bundleID, len(submissions.items))
	for index := range submissions.items {
		submission := &submissions.items[index]
		a := &submission.Attributes
		fmt.Fprintf(out, "\n==================== %d/%d  submission %s ====================\n", index+1, len(submissions.items), submission.ID)
		fmt.Fprintf(out, "Created:   %s\n", a.CreatedDate)
		version := submissions.buildVersions[submission.BuildID]
		fmt.Fprintf(out, "Build:     %s %s\n", orDash(a.BuildBundleID), orDash(version))
		fmt.Fprintf(out, "Device:    %s, OS %s, %s, %s, %s, %s\n", orDash(a.DeviceModel), orDash(a.OSVersion), orDash(a.Architecture),
			orDash(a.Locale), orDash(a.TimeZone), orDash(a.ConnectionType))
		fmt.Fprintf(out, "Uptime:    %s ms   Battery: %s%%   Disk free: %s bytes\n", optionalInt(a.AppUptimeInMilliseconds),
			optionalInt(a.BatteryPercentage), optionalInt(a.DiskBytesAvailable))
		fmt.Fprintf(out, "Tester:    %s\n", orDash(a.Email))
		fmt.Fprintf(out, "Comment:   %s\n", orDash(a.Comment))
		logText, logErr := readASCCrashLog(ctx, api, submission.ID)
		switch {
		case logErr != nil:
			fmt.Fprintf(out, "--- crash log unavailable: %v\n", logErr)
		case strings.TrimSpace(logText) == "":
			fmt.Fprintln(out, "--- no crash log attached to this submission")
		default:
			fmt.Fprintln(out, "--- crash log ---")
			fmt.Fprintln(out, logText)
			fmt.Fprintln(out, "--- end of crash log ---")
		}
	}
	return nil
}

type crashSubmissionList struct {
	items         []feedbackCrashSubmission
	buildVersions map[string]string
}

func listASCCrashSubmissions(ctx context.Context, api *appStoreConnectClient, appID string, limit int) (*crashSubmissionList, error) {
	query := url.Values{
		"sort":           {"-createdDate"},
		"limit":          {strconv.Itoa(limit)},
		"include":        {"build"},
		"fields[builds]": {"version"},
	}
	var response feedbackListResponse
	if err := api.request(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(appID)+"/betaFeedbackCrashSubmissions", query, nil, &response); err != nil {
		return nil, err
	}
	list := &crashSubmissionList{buildVersions: map[string]string{}}
	for _, resource := range response.Included {
		if resource.Type != "builds" {
			continue
		}
		var attributes struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(resource.Attributes, &attributes) == nil {
			list.buildVersions[resource.ID] = "(build " + attributes.Version + ")"
		}
	}
	for _, resource := range response.Data {
		item := feedbackCrashSubmission{ID: resource.ID}
		if len(resource.Attributes) != 0 {
			if err := json.Unmarshal(resource.Attributes, &item.Attributes); err != nil {
				return nil, fmt.Errorf("parse App Store Connect crash submission")
			}
		}
		if resource.Relationships.Build.Data != nil {
			item.BuildID = resource.Relationships.Build.Data.ID
		}
		list.items = append(list.items, item)
	}
	return list, nil
}

func readASCCrashLog(ctx context.Context, api *appStoreConnectClient, submissionID string) (string, error) {
	var response ascSingleResponse
	err := api.request(ctx, http.MethodGet, "/v1/betaFeedbackCrashSubmissions/"+url.PathEscape(submissionID)+"/crashLog",
		url.Values{"fields[betaCrashLogs]": {"logText"}}, nil, &response)
	if err != nil {
		return "", err
	}
	if response.Data == nil {
		return "", errors.New("empty crash log response")
	}
	var attributes struct {
		LogText string `json:"logText"`
	}
	if err := json.Unmarshal(response.Data.Attributes, &attributes); err != nil {
		return "", fmt.Errorf("parse App Store Connect crash log")
	}
	if len(attributes.LogText) > maxFeedbackLogText {
		return attributes.LogText[:maxFeedbackLogText] + "\n[truncated]", nil
	}
	return attributes.LogText, nil
}

func orDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

func optionalInt(value *int64) string {
	if value == nil {
		return "-"
	}
	return strconv.FormatInt(*value, 10)
}
