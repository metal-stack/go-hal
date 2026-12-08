package redfish

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/metal-stack/go-hal"
	"github.com/metal-stack/go-hal/pkg/logger"

	"github.com/metal-stack/go-hal/pkg/api"
	"github.com/stmcginnis/gofish"
	"github.com/stmcginnis/gofish/schemas"
)

type (
	APIClient struct {
		client *gofish.APIClient
		*http.Client
		urlPrefix         string
		user              string
		password          string
		basicAuth         string
		log               logger.Logger
		connectionTimeout time.Duration
	}

	bootOverrideRequest struct {
		Boot schemas.Boot `json:"Boot"`
	}

	bootOrderSetRequest struct {
		Boot struct {
			BootOrder []string `json:"BootOrder"`
		} `json:"Boot"`
	}

	indicatorLEDRequest struct {
		IndicatorLED schemas.IndicatorLED `json:"IndicatorLED"`
	}

	oem struct {
		Dell       *dellServiceRoot       `json:"Dell,omitempty"`
		Supermicro *supermicroServiceRoot `json:"Supermicro,omitempty"`
	}

	dellServiceRoot struct {
		ODataContext      string `json:"@odata.context"`
		ODataType         string `json:"@odata.type"`
		IsBranded         int    `json:"IsBranded"`
		ManagerMACAddress string `json:"ManagerMACAddress"`
		ServiceTag        string `json:"ServiceTag"`
	}

	supermicroServiceRoot struct {
		ODataContext      string `json:"@odata.context"`
		ODataType         string `json:"@odata.type"`
		BoardSerialNumber string `json:"BoardSerialNumber"`
		GUID              string `json:"GUID"`
		BoardID           string `json:"BoardID"`
		MultiNode         struct {
			ConfigurationID       string `json:"ConfigurationID"`
			MCUFirmwareVersion    string `json:"MCUFirmwareVersion"`
			UserDefinedSystemName string `json:"UserDefinedSystemName"`
			SystemPartNo          string `json:"SystemPartNo"`
			SystemSerialNo        string `json:"SystemSerialNo"`
			ChassisPartNo         string `json:"ChassisPartNo"`
			ChassisSerialNo       string `json:"ChassisSerialNo"`
			BackplaneModelName    string `json:"BackplaneModelName"`
			BackplaneSerialNo     string `json:"BackplaneSerialNo"`
			BackplaneRevision     string `json:"BackplaneRevision"`
			TwinType              string `json:"TwinType"`
			BackplaneLocation     string `json:"BackplaneLocation"`
			SelfID                string `json:"SelfID"`
		} `json:"MultiNode"`
	}
)

func New(url, user, password string, insecure bool, log logger.Logger, connectionTimeout *time.Duration) (*APIClient, error) {
	// Create a new instance of gofish and redfish client, ignoring self-signed certs
	config := gofish.ClientConfig{
		Endpoint: url,
		Username: user,
		Password: password,
		Insecure: insecure,
	}

	timeout := 10 * time.Second
	if connectionTimeout != nil {
		timeout = *connectionTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	c, err := gofish.ConnectContext(ctx, config)
	if err != nil {
		return nil, err
	}
	return &APIClient{
		client:            c,
		Client:            c.HTTPClient,
		user:              user,
		password:          password,
		basicAuth:         base64.StdEncoding.EncodeToString([]byte(user + ":" + password)),
		urlPrefix:         fmt.Sprintf("%s/redfish/v1", url),
		log:               log,
		connectionTimeout: timeout,
	}, nil
}

func (c *APIClient) BoardInfo() (*api.Board, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.connectionTimeout)
	defer cancel()
	g := c.client.WithContext(ctx)
	// Query the chassis data using the session token
	if g.Service == nil {
		return nil, fmt.Errorf("gofish service root is not available most likely due to missing username")
	}

	biosVersion := ""
	manufacturer := ""
	model := ""

	systems, err := g.Service.Systems()
	if err != nil {
		c.log.Warnw("ignore system query", "error", err.Error())
	}
	for _, system := range systems {
		if system.BiosVersion != "" {
			biosVersion = system.BiosVersion
			break
		}
	}
	for _, system := range systems {
		if system.Manufacturer != "" {
			manufacturer = system.Manufacturer
			break
		}
	}
	for _, system := range systems {
		if system.Model != "" {
			model = system.Model
			break
		}
	}

	chassis, err := g.Service.Chassis()
	if err != nil {
		c.log.Warnw("ignore system query", "error", err.Error())
	}
	for _, chass := range chassis {
		switch chass.ChassisType {
		case schemas.ComponentChassisType:
			c.log.Warnw("ignoring component chassis type")
		case schemas.RackMountChassisType, schemas.SledChassisType, schemas.BladeChassisType:
			var (
				powerMetric   *api.PowerMetric
				powerSupplies []api.PowerSupply
			)
			power, err := chass.Power()
			if err != nil || power == nil {
				c.log.Warnw("ignoring power detection", "error", err)
			} else {
				for _, pc := range power.PowerControl {
					pm := pc.PowerMetrics
					if pm.AverageConsumedWatts == nil && pm.IntervalInMin == nil {
						continue
					}
					var (
						averageConsumedWatts float32
						intervalInMin        float32
						maxConsumedWatts     float32
						minConsumedWatts     float32
					)
					if pm.AverageConsumedWatts != nil {
						averageConsumedWatts = *pm.AverageConsumedWatts
					}
					if pm.IntervalInMin != nil {
						intervalInMin = float32(*pm.IntervalInMin)
					}
					if pm.MaxConsumedWatts != nil {
						maxConsumedWatts = *pm.MaxConsumedWatts
					}
					if pm.MinConsumedWatts != nil {
						minConsumedWatts = *pm.MinConsumedWatts
					}

					powerMetric = &api.PowerMetric{
						AverageConsumedWatts: averageConsumedWatts,
						IntervalInMin:        intervalInMin,
						MaxConsumedWatts:     maxConsumedWatts,
						MinConsumedWatts:     minConsumedWatts,
					}
					c.log.Debugw("power consumption", "metrics", powerMetric)
					break
				}
				for _, ps := range power.PowerSupplies {
					powerSupplies = append(powerSupplies, api.PowerSupply{
						Status: api.Status{
							Health: string(ps.Status.Health),
							State:  string(ps.Status.State),
						},
					})
					c.log.Debugw("powersupplies", "powersupply", ps)
				}
			}

			c.log.Debugw("got chassis",
				"Manufacturer", manufacturer, "Model", model, "Name", chass.Name,
				"PartNumber", chass.PartNumber, "SerialNumber", chass.SerialNumber,
				"BiosVersion", biosVersion, "led", chass.LocationIndicatorActive)

			var (
				bmc *api.BMC
				oem oem
			)

			if err := json.Unmarshal(chass.OEM, &oem); err == nil {
				if oem.Supermicro != nil {
					bmc = &api.BMC{
						ChassisPartNumber:   chass.PartNumber,
						ChassisPartSerial:   chass.SerialNumber,
						BoardMfg:            chass.Manufacturer,
						BoardPartNumber:     chass.Model,
						ProductManufacturer: manufacturer,
						ProductSerial:       g.Service.ServiceIdentification,
					}

					if oem.Supermicro.BoardSerialNumber != "" {
						bmc.BoardMfgSerial = oem.Supermicro.BoardSerialNumber
					}
					if oem.Supermicro.MultiNode.SystemPartNo != "" {
						bmc.ProductPartNumber = oem.Supermicro.MultiNode.SystemPartNo
					}
				}
				if oem.Dell != nil {
					bmc = &api.BMC{
						ChassisPartNumber:   chass.PartNumber,
						ChassisPartSerial:   chass.SerialNumber,
						BoardMfg:            manufacturer,
						ProductManufacturer: g.Service.Vendor,
						ProductPartNumber:   chass.PartNumber,
						ProductSerial:       g.Service.ServiceIdentification,
					}
				}
			}

			return &api.Board{
				VendorString:  manufacturer,
				Model:         model,
				PartNumber:    chass.PartNumber,
				SerialNumber:  chass.SerialNumber,
				BiosVersion:   biosVersion,
				IndicatorLED:  toMetalLEDState(chass.IndicatorLED), //nolint:staticcheck
				PowerMetric:   powerMetric,
				PowerSupplies: powerSupplies,
				BMC:           bmc,
			}, nil
		default:
			c.log.Infow("unsupported chassis type", "type", chass.ChassisType)
		}
	}
	return nil, fmt.Errorf("no board detected: #chassis:%d", len(chassis))
}

func toMetalLEDState(state schemas.IndicatorLED) string {
	switch state {
	case schemas.BlinkingIndicatorLED, schemas.LitIndicatorLED:
		return "LED-ON"
	case schemas.OffIndicatorLED, schemas.UnknownIndicatorLED:
		return "LED-OFF"
	default:
		return "LED-OFF"
	}
}

// MachineUUID retrieves a unique uuid for this (hardware) machine
func (c *APIClient) MachineUUID() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.connectionTimeout)
	defer cancel()
	g := c.client.WithContext(ctx)
	systems, err := g.Service.Systems()
	if err != nil {
		c.log.Errorw("error during system query, unable to detect uuid", "error", err.Error())
		return "", err
	}
	for _, system := range systems {
		if system.UUID != "" {
			return system.UUID, nil
		}
	}
	return "", fmt.Errorf("failed to detect machine UUID")
}

func (c *APIClient) PowerState() (hal.PowerState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.connectionTimeout)
	defer cancel()
	g := c.client.WithContext(ctx)
	systems, err := g.Service.Systems()
	if err != nil {
		c.log.Warnw("ignore system query", "error", err.Error())
	}
	for _, system := range systems {
		if system.PowerState != "" {
			return hal.GuessPowerState(string(system.PowerState)), nil
		}
	}
	return hal.PowerUnknownState, nil
}

func (c *APIClient) PowerOn() error {
	return c.setPower(schemas.ForceOnResetType)
}

func (c *APIClient) PowerOff() error {
	return c.setPower(schemas.ForceOffResetType)
}

func (c *APIClient) PowerReset() error {
	return c.setPower(schemas.ForceRestartResetType)
}

func (c *APIClient) PowerCycle() error {
	return c.setPower(schemas.PowerCycleResetType)
}

func (c *APIClient) setPower(resetType schemas.ResetType) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.connectionTimeout)
	defer cancel()
	g := c.client.WithContext(ctx)
	systems, err := g.Service.Systems()
	if err != nil {
		c.log.Warnw("ignore system query", "error", err.Error())
	}
	for _, system := range systems {
		if _, err = system.Reset(resetType); err == nil {
			return nil
		}
	}
	return fmt.Errorf("failed to set power to %s %w", resetType, err)
}

// SetChassisIdentifyLEDState sets the chassis identify LED to given state
func (c *APIClient) SetChassisIdentifyLEDState(state hal.IdentifyLEDState) error {
	switch state {
	case hal.IdentifyLEDStateOff:
		return c.SetChassisIdentifyLEDOff()
	case hal.IdentifyLEDStateOn:
		return c.SetChassisIdentifyLEDOn()
	case hal.IdentifyLEDStateUnknown:
		fallthrough
	default:
		return fmt.Errorf("unknown identify LED state: %s", state)
	}
}

// SetChassisIdentifyLEDOn turns on the chassis identify LED
func (c *APIClient) SetChassisIdentifyLEDOn() error {
	payload := indicatorLEDRequest{
		IndicatorLED: schemas.LitIndicatorLED,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, fmt.Sprintf("%s/Chassis/1", c.urlPrefix), bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.addHeadersAndAuth(req)

	resp, err := c.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return fmt.Errorf("unable to turn on the chassis identify LED %w", err)
	}
	return nil
}

// SetChassisIdentifyLEDOff turns off the chassis identify LED
func (c *APIClient) SetChassisIdentifyLEDOff() error {
	payload := indicatorLEDRequest{
		IndicatorLED: schemas.OffIndicatorLED,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, fmt.Sprintf("%s/Chassis/1", c.urlPrefix), bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.addHeadersAndAuth(req)

	resp, err := c.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return fmt.Errorf("unable to turn off the chassis identify LED %w", err)
	}
	return nil
}

func (c *APIClient) SetBootTarget(target hal.BootTarget) error {
	switch target {
	case hal.BootTargetBIOS:
		return c.setNextBootBIOS()
	case hal.BootTargetDisk:
		return c.setPersistentHDD()
	case hal.BootTargetPXE:
		fallthrough
	default:
		return c.setPersistentPXE()
	}
}

func (c *APIClient) setPersistentPXE() error {
	payload := bootOverrideRequest{
		Boot: schemas.Boot{
			BootSourceOverrideEnabled: schemas.ContinuousBootSourceOverrideEnabled,
			BootSourceOverrideMode:    schemas.UEFIBootSourceOverrideMode,
			BootSourceOverrideTarget:  schemas.PxeBootSource,
		},
	}
	return c.setBootTargetOverride(payload)
}

func (c *APIClient) setPersistentHDD() error {
	payload := bootOverrideRequest{
		Boot: schemas.Boot{
			BootSourceOverrideEnabled: schemas.ContinuousBootSourceOverrideEnabled,
			BootSourceOverrideMode:    schemas.UEFIBootSourceOverrideMode,
			BootSourceOverrideTarget:  schemas.HddBootSource,
		},
	}
	return c.setBootTargetOverride(payload)
}

func (c *APIClient) setBootTargetOverride(payload bootOverrideRequest) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.connectionTimeout)
	defer cancel()
	g := c.client.WithContext(ctx)
	systems, err := g.Service.Systems()
	if err != nil {
		return fmt.Errorf("unable to query systems: %w", err)
	}

	if len(systems) == 0 {
		return fmt.Errorf("no system found to set boot target")
	}

	if len(systems) > 1 {
		c.log.Warnw("multiple systems found, ignoring all but the first one", "count", len(systems))
	}

	// Assuming there's typically one primary system.
	system := systems[0]

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, fmt.Sprintf("%s/Systems/%s", c.urlPrefix, system.ID), bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.addHeadersAndAuth(req)

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("unable to override boot order %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("unable to override boot order, http status: %s", resp.Status)
	}
	return nil
}

func (c *APIClient) addHeadersAndAuth(req *http.Request) {
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Authorization", "Basic "+c.basicAuth)
	req.Header.Add("If-Match", "*")
	req.SetBasicAuth(c.user, c.password)
}

func (c *APIClient) setNextBootBIOS() error {
	payload := bootOverrideRequest{
		Boot: schemas.Boot{
			BootSourceOverrideEnabled: schemas.OnceBootSourceOverrideEnabled,
			BootSourceOverrideMode:    schemas.UEFIBootSourceOverrideMode,
			BootSourceOverrideTarget:  schemas.BiosSetupBootSource,
		},
	}
	return c.setBootTargetOverride(payload)
}

func (c *APIClient) BMC() (*api.BMC, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.connectionTimeout)
	defer cancel()
	g := c.client.WithContext(ctx)
	systems, err := g.Service.Systems()
	if err != nil {
		c.log.Warnw("ignore system query", "error", err.Error())
	}

	chassis, err := g.Service.Chassis()
	if err != nil {
		c.log.Warnw("ignore system query", "error", err.Error())
	}

	bmc := &api.BMC{}

	for _, system := range systems {
		bmc.ProductManufacturer = system.Manufacturer
		bmc.ProductPartNumber = system.PartNumber
		bmc.ProductSerial = system.SerialNumber
	}

	for _, chass := range chassis {
		switch chass.ChassisType {
		case schemas.ComponentChassisType:
			c.log.Warnw("ignoring component chassis type")
		case schemas.RackMountChassisType, schemas.SledChassisType, schemas.BladeChassisType:
			bmc.ChassisPartNumber = chass.PartNumber
			bmc.ChassisPartSerial = chass.SerialNumber

			bmc.BoardMfg = chass.Manufacturer
		default:
			c.log.Infow("unsupported chassis type", "type", chass.ChassisType)

		}
	}

	//TODO find bmc.BoardMfgSerial and bmc.BoardPartNumber

	return bmc, nil
}

func (c *APIClient) GetBootOptions() ([]*schemas.BootOption, error) {
	// The curl command here would be curl -k -u <user>:<pwd> https://10.1.1.18/redfish/v1/Systems/System.Embedded.1/BootOptions
	ctx, cancel := context.WithTimeout(context.Background(), c.connectionTimeout)
	defer cancel()
	g := c.client.WithContext(ctx)
	systems, err := g.Service.Systems()
	if err != nil {
		c.log.Warnw("ignore system query", "error", err.Error())
	}
	for _, system := range systems {
		bootOptions, err := system.BootOptions()
		if err != nil {
			c.log.Warnw("ignore boot options query", "error", err.Error())
			continue
		}
		if len(bootOptions) == 0 {
			c.log.Warnw("no boot options found", "error")
			continue
		}
		if len(system.Boot.BootOrder) == 0 {
			c.log.Warnw("no boot order found", "error")
			continue
		}
		return bootOptions, nil
	}

	return nil, fmt.Errorf("failed to get boot options")
}

// SetBootOrder sets the boot order to match the sequence of the boot option entries
func (c *APIClient) SetBootOrder(entries []*schemas.BootOption) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.connectionTimeout)
	defer cancel()
	g := c.client.WithContext(ctx)
	systems, err := g.Service.Systems()
	if err != nil {
		return fmt.Errorf("unable to query systems: %w", err)
	}

	if len(systems) == 0 {
		return fmt.Errorf("no system found to set boot order")
	}

	if len(systems) > 1 {
		c.log.Warnw("multiple systems found, ignoring all but the first one", "count", len(systems))
	}

	// Assuming there's typically one primary system.
	system := systems[0]

	var bootOrder []string
	for _, entry := range entries {
		bootOrder = append(bootOrder, entry.ID)
	}

	if len(system.Boot.BootOrder) == 0 {
		c.log.Errorw("no boot order found")
	}

	payload := bootOrderSetRequest{}
	payload.Boot.BootOrder = bootOrder

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, fmt.Sprintf("%s/Systems/%s", c.urlPrefix, system.ID), bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.addHeadersAndAuth(req)
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("unable to set boot order: %w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("unable to set boot order, http status: %s", resp.Status)
	}

	return nil
}

// UpdateFirmware triggers a firmware update using the given URL
// BMC analyzes the file and chooses the right component to update
func (c *APIClient) UpdateFirmware(url string) error {
	// TODO NEEDS TESTING !!!
	updateURL := c.urlPrefix + "/UpdateService/Actions/UpdateService.SimpleUpdate"

	payload := struct {
		ImageURI string `json:"ImageURI,omitempty"`
	}{
		ImageURI: url,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, updateURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.addHeadersAndAuth(req)

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("unable to trigger update: %w", err)
	}
	defer func() {
		err = resp.Body.Close()
		if err != nil {
			c.log.Warnw("unable to close response body", "error", err)
		}
	}()

	body, _ = io.ReadAll(resp.Body)
	// The response code is 202 for accepted, and we normally get no body
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		c.log.Infow("Update triggered successfully: %s\n", string(body))
	} else {
		return fmt.Errorf("update failed with status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}
