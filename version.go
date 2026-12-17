package endpointblank

// Version is this library's version. It is sent to intake on every call as
// the x-epb-sdk header (see SDKHeader) and in endpoint registrations as
// lib_version.
const Version = "0.1.0"

// SDKHeader is the value of the x-epb-sdk header sent on every call to
// intake: "go/<Version>". intake ignores it today; it is there so intake can
// record the oldest SDK version seen per credential before it moves an
// organization to another intake hostname.
func SDKHeader() string { return "go/" + Version }
