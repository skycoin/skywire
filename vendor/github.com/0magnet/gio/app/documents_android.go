// SPDX-License-Identifier: Unlicense OR MIT

package app

/*
#include <jni.h>

static void jni_GetByteArrayRegion(JNIEnv *env, jbyteArray arr, jsize start, jsize len, void *buf) {
	(*env)->GetByteArrayRegion(env, arr, start, len, (jbyte *)buf);
}

static void jni_SetByteArrayRegion(JNIEnv *env, jbyteArray arr, jsize start, jsize len, const void *buf) {
	(*env)->SetByteArrayRegion(env, arr, start, len, (const jbyte *)buf);
}
*/
import "C"

import (
	"encoding/json"
	"errors"
	"io"
	"unsafe"
)

// The Java side, GioDocumentsProvider, takes every answer but file data as
// JSON: an object with the result, or with "error" set.

type documentJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType,omitempty"`
	Dir      bool   `json:"dir,omitempty"`
	Size     int64  `json:"size"`
	ModTime  int64  `json:"modTime,omitempty"` // milliseconds since the epoch
	Writable bool   `json:"writable,omitempty"`
}

type rootJSON struct {
	ID         string `json:"id"`
	DocumentID string `json:"documentId"`
	Title      string `json:"title"`
	Summary    string `json:"summary,omitempty"`
	Writable   bool   `json:"writable,omitempty"`
}

var errDocumentsUnsupported = errors.New("not supported")

func documentToJSON(d Document) documentJSON {
	j := documentJSON{ID: d.ID, Name: d.Name, MimeType: d.MimeType, Dir: d.Dir, Size: d.Size, Writable: d.Writable}
	if !d.ModTime.IsZero() {
		j.ModTime = d.ModTime.UnixMilli()
	}
	return j
}

// documentsAnswer returns v, or err when it is set, as JSON for Java.
func documentsAnswer(env *C.JNIEnv, v any, err error) C.jstring {
	var out []byte
	if err != nil {
		out, _ = json.Marshal(map[string]string{"error": err.Error()})
	} else {
		out, err = json.Marshal(v)
		if err != nil {
			out, _ = json.Marshal(map[string]string{"error": err.Error()})
		}
	}
	return javaString(env, string(out))
}

func documentsRootsChanged() {
	jvm := javaVM()
	if jvm == nil {
		return
	}
	runInJVM(jvm, func(env *C.JNIEnv) {
		m := getStaticMethodID(env, android.gioCls, "documentsRootsChanged", "(Landroid/content/Context;)V")
		callStaticVoidMethod(env, android.gioCls, m, jvalue(android.appCtx))
	})
}

func documentsChildrenChanged(parentID string) {
	jvm := javaVM()
	if jvm == nil {
		return
	}
	runInJVM(jvm, func(env *C.JNIEnv) {
		m := getStaticMethodID(env, android.gioCls, "documentsChildrenChanged", "(Landroid/content/Context;Ljava/lang/String;)V")
		callStaticVoidMethod(env, android.gioCls, m, jvalue(android.appCtx), jvalue(javaString(env, parentID)))
	})
}

//export Java_org_gioui_GioDocumentsProvider_nativeRoots
func Java_org_gioui_GioDocumentsProvider_nativeRoots(env *C.JNIEnv, class C.jclass) C.jstring {
	roots := []rootJSON{}
	if p := documentsProvider(); p != nil && p.Roots != nil {
		for _, r := range p.Roots() {
			roots = append(roots, rootJSON{ID: r.ID, DocumentID: r.DocumentID, Title: r.Title, Summary: r.Summary, Writable: r.Writable})
		}
	}
	return documentsAnswer(env, map[string]any{"roots": roots}, nil)
}

//export Java_org_gioui_GioDocumentsProvider_nativeDocument
func Java_org_gioui_GioDocumentsProvider_nativeDocument(env *C.JNIEnv, class C.jclass, jid C.jstring) C.jstring {
	p := documentsProvider()
	if p == nil || p.Document == nil {
		return documentsAnswer(env, nil, errDocumentsUnsupported)
	}
	d, err := p.Document(goString(env, jid))
	return documentsAnswer(env, documentToJSON(d), err)
}

//export Java_org_gioui_GioDocumentsProvider_nativeChildren
func Java_org_gioui_GioDocumentsProvider_nativeChildren(env *C.JNIEnv, class C.jclass, jid C.jstring) C.jstring {
	p := documentsProvider()
	if p == nil || p.Children == nil {
		return documentsAnswer(env, nil, errDocumentsUnsupported)
	}
	ds, err := p.Children(goString(env, jid))
	children := make([]documentJSON, 0, len(ds))
	for _, d := range ds {
		children = append(children, documentToJSON(d))
	}
	if errors.Is(err, DocumentsLoading) {
		return documentsAnswer(env, map[string]any{"children": children, "loading": true}, nil)
	}
	return documentsAnswer(env, map[string]any{"children": children}, err)
}

//export Java_org_gioui_GioDocumentsProvider_nativeOpen
func Java_org_gioui_GioDocumentsProvider_nativeOpen(env *C.JNIEnv, class C.jclass, jid, jmode C.jstring) C.jstring {
	p := documentsProvider()
	if p == nil || p.Open == nil {
		return documentsAnswer(env, nil, errDocumentsUnsupported)
	}
	f, err := p.Open(goString(env, jid), goString(env, jmode))
	if err != nil {
		return documentsAnswer(env, nil, err)
	}
	return documentsAnswer(env, map[string]int64{"handle": documentFileAdd(f)}, nil)
}

//export Java_org_gioui_GioDocumentsProvider_nativeSize
func Java_org_gioui_GioDocumentsProvider_nativeSize(env *C.JNIEnv, class C.jclass, h C.jlong) C.jlong {
	f, ok := documentFile(int64(h))
	if !ok || f.Size == nil {
		return -1
	}
	n, err := f.Size()
	if err != nil {
		return -1
	}
	return C.jlong(n)
}

//export Java_org_gioui_GioDocumentsProvider_nativeRead
func Java_org_gioui_GioDocumentsProvider_nativeRead(env *C.JNIEnv, class C.jclass, h, off C.jlong, size C.jint, data C.jbyteArray) C.jint {
	f, ok := documentFile(int64(h))
	if !ok || f.ReadAt == nil {
		return -1
	}
	buf := make([]byte, int(size))
	n, err := f.ReadAt(buf, int64(off))
	if err != nil && !errors.Is(err, io.EOF) {
		return -1
	}
	if n > 0 {
		C.jni_SetByteArrayRegion(env, data, 0, C.jsize(n), unsafe.Pointer(&buf[0]))
	}
	return C.jint(n)
}

//export Java_org_gioui_GioDocumentsProvider_nativeWrite
func Java_org_gioui_GioDocumentsProvider_nativeWrite(env *C.JNIEnv, class C.jclass, h, off C.jlong, size C.jint, data C.jbyteArray) C.jint {
	f, ok := documentFile(int64(h))
	if !ok || f.WriteAt == nil {
		return -1
	}
	if size <= 0 {
		return 0
	}
	buf := make([]byte, int(size))
	C.jni_GetByteArrayRegion(env, data, 0, C.jsize(size), unsafe.Pointer(&buf[0]))
	n, err := f.WriteAt(buf, int64(off))
	if err != nil {
		return -1
	}
	return C.jint(n)
}

//export Java_org_gioui_GioDocumentsProvider_nativeSync
func Java_org_gioui_GioDocumentsProvider_nativeSync(env *C.JNIEnv, class C.jclass, h C.jlong) C.jint {
	f, ok := documentFile(int64(h))
	if !ok {
		return -1
	}
	if f.Sync != nil {
		if err := f.Sync(); err != nil {
			return -1
		}
	}
	return 0
}

//export Java_org_gioui_GioDocumentsProvider_nativeClose
func Java_org_gioui_GioDocumentsProvider_nativeClose(env *C.JNIEnv, class C.jclass, h C.jlong) {
	if f, ok := documentFileRemove(int64(h)); ok && f.Close != nil {
		f.Close()
	}
}

//export Java_org_gioui_GioDocumentsProvider_nativeCreate
func Java_org_gioui_GioDocumentsProvider_nativeCreate(env *C.JNIEnv, class C.jclass, jparent, jname C.jstring, dir C.jboolean) C.jstring {
	p := documentsProvider()
	if p == nil || p.Create == nil {
		return documentsAnswer(env, nil, errDocumentsUnsupported)
	}
	id, err := p.Create(goString(env, jparent), goString(env, jname), dir == C.JNI_TRUE)
	return documentsAnswer(env, map[string]string{"id": id}, err)
}

//export Java_org_gioui_GioDocumentsProvider_nativeDelete
func Java_org_gioui_GioDocumentsProvider_nativeDelete(env *C.JNIEnv, class C.jclass, jid C.jstring) C.jstring {
	p := documentsProvider()
	if p == nil || p.Delete == nil {
		return documentsAnswer(env, nil, errDocumentsUnsupported)
	}
	return documentsAnswer(env, map[string]string{}, p.Delete(goString(env, jid)))
}

//export Java_org_gioui_GioDocumentsProvider_nativeRename
func Java_org_gioui_GioDocumentsProvider_nativeRename(env *C.JNIEnv, class C.jclass, jid, jname C.jstring) C.jstring {
	p := documentsProvider()
	if p == nil || p.Rename == nil {
		return documentsAnswer(env, nil, errDocumentsUnsupported)
	}
	id, err := p.Rename(goString(env, jid), goString(env, jname))
	return documentsAnswer(env, map[string]string{"id": id}, err)
}

//export Java_org_gioui_GioDocumentsProvider_nativeIsChild
func Java_org_gioui_GioDocumentsProvider_nativeIsChild(env *C.JNIEnv, class C.jclass, jparent, jid C.jstring) C.jboolean {
	p := documentsProvider()
	if p == nil || p.IsChild == nil {
		return C.JNI_FALSE
	}
	return javaBool(p.IsChild(goString(env, jparent), goString(env, jid)))
}
