package esphomedevice

import (
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/ygelfand/go-esphome-device/api"
)

// An Action is something Home Assistant can call on the device, registered as esphome.<node>_<name>.
// Unlike an entity it holds no state: it takes arguments, does something, and may answer.
//
// Answering is how a device serves what a state cannot carry — bytes, or a list. Home Assistant decodes
// the answer as JSON and gives it to whoever called with return_response, so Answers must marshal to a
// JSON object.
type Action struct {
	Name        string
	Description string
	Args        []Arg

	// Run does the work. What it returns becomes the answer; nil means there is none. An error reaches
	// the caller as a failed action with its message.
	Run func(Call) (any, error)

	// Answers says the action has something to say. Home Assistant refuses return_response on one that
	// does not, and refuses to wait for one that says it only ever answers.
	Answers bool

	Response Response
}

type Response int

const (
	ResponseFromAnswers Response = iota
	ResponseNone
	ResponseStatus
	ResponseOptional
	ResponseOnly
)

// ArgType is what an argument carries. Home Assistant checks a call against these before it arrives.
type ArgType int

const (
	ArgString ArgType = iota
	ArgInt
	ArgFloat
	ArgBool
)

type Arg struct {
	Name        string
	Type        ArgType
	Description string
	Example     string
}

// Call is one invocation's arguments, by name.
type Call struct {
	args map[string]*api.ExecuteServiceArgument
}

func NewCall(args map[string]any) (Call, error) {
	c := Call{args: make(map[string]*api.ExecuteServiceArgument, len(args))}
	for name, v := range args {
		switch v := v.(type) {
		case string:
			c.args[name] = &api.ExecuteServiceArgument{String_: v}
		case bool:
			c.args[name] = &api.ExecuteServiceArgument{Bool_: v}
		case int:
			c.args[name] = &api.ExecuteServiceArgument{Int_: int32(v)}
		case float64:
			if v == float64(int32(v)) {
				c.args[name] = &api.ExecuteServiceArgument{Int_: int32(v), Float_: float32(v)}
			} else {
				c.args[name] = &api.ExecuteServiceArgument{Float_: float32(v)}
			}
		default:
			return Call{}, fmt.Errorf("argument %q: %T is not a string, number or bool", name, v)
		}
	}
	return c, nil
}

func (c Call) String(name string) string {
	if a := c.args[name]; a != nil {
		return a.GetString_()
	}
	return ""
}

// Int reads an integer argument. Home Assistant sends an int in one of two fields depending on how old
// the client is, so both are read and whichever is set wins.
func (c Call) Int(name string) int {
	a := c.args[name]
	if a == nil {
		return 0
	}
	if v := a.GetInt_(); v != 0 {
		return int(v)
	}
	return int(a.GetLegacyInt())
}

func (c Call) Float(name string) float32 {
	if a := c.args[name]; a != nil {
		return a.GetFloat_()
	}
	return 0
}

func (c Call) Bool(name string) bool {
	if a := c.args[name]; a != nil {
		return a.GetBool_()
	}
	return false
}

func (a *Action) key() uint32 { return fnv1("action:" + a.Name) }

func (a *Action) describe() proto.Message {
	args := make([]*api.ListEntitiesServicesArgument, 0, len(a.Args))
	for _, arg := range a.Args {
		args = append(args, &api.ListEntitiesServicesArgument{
			Name:        arg.Name,
			Type:        wireType(arg.Type),
			Description: arg.Description,
			Example:     arg.Example,
		})
	}

	return &api.ListEntitiesServicesResponse{
		Name:             a.Name,
		Description:      a.Description,
		Key:              a.key(),
		Args:             args,
		SupportsResponse: a.supports(),
	}
}

func (a *Action) supports() api.SupportsResponseType {
	switch a.Response {
	case ResponseNone:
		return api.SupportsResponseType_SUPPORTS_RESPONSE_NONE
	case ResponseStatus:
		return api.SupportsResponseType_SUPPORTS_RESPONSE_STATUS
	case ResponseOptional:
		return api.SupportsResponseType_SUPPORTS_RESPONSE_OPTIONAL
	case ResponseOnly:
		return api.SupportsResponseType_SUPPORTS_RESPONSE_ONLY
	}
	if a.Answers {
		return api.SupportsResponseType_SUPPORTS_RESPONSE_OPTIONAL
	}
	return api.SupportsResponseType_SUPPORTS_RESPONSE_NONE
}

func wireType(t ArgType) api.ServiceArgType {
	switch t {
	case ArgInt:
		return api.ServiceArgType_SERVICE_ARG_TYPE_INT
	case ArgFloat:
		return api.ServiceArgType_SERVICE_ARG_TYPE_FLOAT
	case ArgBool:
		return api.ServiceArgType_SERVICE_ARG_TYPE_BOOL
	default:
		return api.ServiceArgType_SERVICE_ARG_TYPE_STRING
	}
}

func (a *Action) call(m *api.ExecuteServiceRequest) proto.Message {
	named := make(map[string]*api.ExecuteServiceArgument, len(m.GetArgs()))
	for i, arg := range m.GetArgs() {
		if i < len(a.Args) {
			named[a.Args[i].Name] = arg
		}
	}

	answer, err := a.Run(Call{args: named})
	if m.GetCallId() == 0 {
		return nil
	}

	reply := &api.ExecuteServiceResponse{CallId: m.GetCallId(), Success: err == nil}
	if err != nil {
		reply.ErrorMessage = err.Error()
		return reply
	}
	if answer == nil || !m.GetReturnResponse() {
		return reply
	}

	data, err := json.Marshal(answer)
	if err != nil {
		reply.Success = false
		reply.ErrorMessage = fmt.Sprintf("encoding the answer failed: %v", err)
		return reply
	}
	reply.ResponseData = data
	return reply
}
