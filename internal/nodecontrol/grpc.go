package nodecontrol

import (
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const connectMethod = "/virtoka.node.control.v1.Control/Connect"

var connectStream = grpc.StreamDesc{
	StreamName:    "Connect",
	ServerStreams: true,
	ClientStreams: true,
}

type grpcControlServer interface {
	Connect(grpc.ServerStream) error
}

func registerGRPCServer(server *grpc.Server, service grpcControlServer) {
	server.RegisterService(&grpc.ServiceDesc{
		ServiceName: "virtoka.node.control.v1.Control",
		HandlerType: (*grpcControlServer)(nil),
		Streams: []grpc.StreamDesc{{
			StreamName: "Connect", ServerStreams: true, ClientStreams: true,
			Handler: func(implementation any, stream grpc.ServerStream) error {
				return implementation.(grpcControlServer).Connect(stream)
			},
		}},
	}, service)
}

func sendEnvelope(stream interface{ SendMsg(any) error }, value envelope) error {
	raw, err := marshalEnvelope(value)
	if err != nil {
		return err
	}
	return stream.SendMsg(wrapperspb.Bytes(raw))
}

func receiveEnvelope(stream interface{ RecvMsg(any) error }) (envelope, error) {
	message := new(wrapperspb.BytesValue)
	if err := stream.RecvMsg(message); err != nil {
		return envelope{}, err
	}
	return unmarshalEnvelope(message.Value)
}
