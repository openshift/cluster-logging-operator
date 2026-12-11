package api

// Config represents a configuration for the OpenTelemetryContrib collector
type Config struct {
	Extensions Extensions `yaml:"extensions,omitempty"`

	Receivers Receivers `yaml:"receivers,omitempty"`

	Processors Processors `yaml:"processors,omitempty"`

	Exporters Exporters `yaml:"exporters,omitempty"`

	Connectors Connectors `yaml:"connectors,omitempty"`

	Service Service `yaml:"service,omitempty"`
}

type Service struct {
	Extensions []string  `yaml:"extensions,omitempty"`
	Pipelines  Pipelines `yaml:"pipelines,omitempty"`
}

func (s Service) AddPipeline(pipeline *Pipeline) {
	s.Pipelines.Add(pipeline)
}

func NewConfig() *Config {
	c := &Config{
		Extensions: make(Extensions),
		Receivers:  make(Receivers),
		Processors: make(Processors),
		Exporters:  make(Exporters),
		Connectors: make(Connectors),
		Service: Service{
			Pipelines: make(Pipelines),
		},
	}
	return c
}

func (c *Config) AddReceivers(receivers Receivers) {
	for id, s := range receivers {
		c.Receivers[id] = s
	}
}

func (c *Config) AddProcessors(processors Processors) {
	for id, p := range processors {
		c.Processors[id] = p
	}
}

func (c *Config) AddExporters(exporters Exporters) {
	for id, s := range exporters {
		c.Exporters[id] = s
	}
}

func (c *Config) AddConnectors(connectors Connectors) {
	for id, conn := range connectors {
		c.Connectors[id] = conn
	}
}

func (c *Config) AddExtensions(exts Extensions) {
	for id, e := range exts {
		c.Extensions[id] = e
		c.Service.Extensions = append(c.Service.Extensions, id)
	}
}
