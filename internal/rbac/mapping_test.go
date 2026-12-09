package rbac

import (
	"testing"

	v1 "github.com/nickheyer/discopanel/pkg/proto/discopanel/v1"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Every RPC must be explicitly classified, because the auth interceptor
// denies procedures that have no mapping.
func TestAllProceduresMapped(t *testing.T) {
	_ = v1.File_discopanel_v1_server_proto // ensure descriptors are registered
	count := 0
	protoregistry.GlobalFiles.RangeFilesByPackage("discopanel.v1", func(fd protoreflect.FileDescriptor) bool {
		svcs := fd.Services()
		for i := 0; i < svcs.Len(); i++ {
			svc := svcs.Get(i)
			methods := svc.Methods()
			for j := 0; j < methods.Len(); j++ {
				count++
				proc := "/" + string(svc.FullName()) + "/" + string(methods.Get(j).Name())
				_, perm := ProcedurePermissions[proc]
				if !perm && !PublicProcedures[proc] && !AuthenticatedOnlyProcedures[proc] {
					t.Errorf("procedure %s has no RBAC mapping", proc)
				}
			}
		}
		return true
	})
	if count == 0 {
		t.Fatal("no procedures found in registry")
	}
}
