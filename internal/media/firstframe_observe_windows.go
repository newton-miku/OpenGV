//go:build windows && cgo && ogv_firstframe_observe

// Diagnostic-only: location of an unhandled process failure in the generated-picture fixture.
package media

/*
#include <windows.h>
#include <stdint.h>
#include <stdio.h>
static LPTOP_LEVEL_EXCEPTION_FILTER ogv_prev_fixture_filter;
static LONG WINAPI ogv_fixture_location(EXCEPTION_POINTERS* p) {
    if (p && p->ExceptionRecord) {
        uintptr_t ip = (uintptr_t)p->ExceptionRecord->ExceptionAddress;
        MEMORY_BASIC_INFORMATION mi = {0};
        for (unsigned pass=0; pass<2; ++pass) {
            uintptr_t pc = ip;
            if (pass) {
                if (!p->ContextRecord) break;
                uintptr_t sp = (uintptr_t)p->ContextRecord->Rsp, ret=0; SIZE_T got=0;
                if (!ReadProcessMemory(GetCurrentProcess(), (const void*)sp, &ret, sizeof(ret), &got) || got!=sizeof(ret)) break;
                pc = ret;
            }
            char path[MAX_PATH]={0}, buf[300];
            if (VirtualQuery((void*)pc, &mi, sizeof(mi)) && mi.Type==MEM_IMAGE) {
                DWORD n=GetModuleFileNameA((HMODULE)mi.AllocationBase,path,sizeof(path)); char* last=path;
                for (DWORD j=0;j<n;++j) if (path[j]==92 || path[j]==47) last=path+j+1;
                _snprintf(buf,sizeof(buf)-1,"FIXTURE_CRASH_%s code=%08lx module=%s offset=%llx\r\n", pass?"STACK_TOP":"IP",p->ExceptionRecord->ExceptionCode,last,(unsigned long long)(pc-(uintptr_t)mi.AllocationBase));
            } else _snprintf(buf,sizeof(buf)-1,"FIXTURE_CRASH_%s code=%08lx no_image ip=%llx\r\n",pass?"STACK_TOP":"IP",p->ExceptionRecord->ExceptionCode,(unsigned long long)pc);
            buf[sizeof(buf)-1]=0; DWORD nw=0;
            WriteFile(GetStdHandle(STD_ERROR_HANDLE),buf,(DWORD)lstrlenA(buf),&nw,NULL);
        }
    }
    return ogv_prev_fixture_filter ? ogv_prev_fixture_filter(p) : EXCEPTION_CONTINUE_SEARCH;
}
static void ogv_observe_firstframe(void) { ogv_prev_fixture_filter=SetUnhandledExceptionFilter(ogv_fixture_location); }
*/
import "C"

func init() { C.ogv_observe_firstframe() }
