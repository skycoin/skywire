//go:build android && cgo

// Package commands cmd/skywire/commands/sh_window_device_android.go c4-vis-cli
package commands

/*
#include <jni.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/system_properties.h>

// androidIDCall reads Settings.Secure.ANDROID_ID, NULL when a step fails.
static char *androidIDCall(JNIEnv *env, jobject ctx) {
	jclass ctxClass = (*env)->GetObjectClass(env, ctx);
	jmethodID resolverGet = (*env)->GetMethodID(env, ctxClass, "getContentResolver", "()Landroid/content/ContentResolver;");
	if (resolverGet == NULL) return NULL;
	jobject resolver = (*env)->CallObjectMethod(env, ctx, resolverGet);
	if ((*env)->ExceptionCheck(env) || resolver == NULL) return NULL;
	jclass secure = (*env)->FindClass(env, "android/provider/Settings$Secure");
	if (secure == NULL) return NULL;
	jmethodID stringGet = (*env)->GetStaticMethodID(env, secure, "getString", "(Landroid/content/ContentResolver;Ljava/lang/String;)Ljava/lang/String;");
	if (stringGet == NULL) return NULL;
	jstring name = (*env)->NewStringUTF(env, "android_id");
	if (name == NULL) return NULL;
	jstring id = (jstring)(*env)->CallStaticObjectMethod(env, secure, stringGet, resolver, name);
	if ((*env)->ExceptionCheck(env) || id == NULL) return NULL;
	const char *chars = (*env)->GetStringUTFChars(env, id, NULL);
	if (chars == NULL) return NULL;
	char *copy = strdup(chars);
	(*env)->ReleaseStringUTFChars(env, id, chars);
	return copy;
}

// androidIDRead attaches the thread to the JVM when needed. The caller frees the result.
static char *androidIDRead(uintptr_t jvmPtr, uintptr_t ctxPtr) {
	JavaVM *jvm = (JavaVM *)jvmPtr;
	JNIEnv *env = NULL;
	int attached = 0;
	if (jvm == NULL || ctxPtr == 0) return NULL;
	if ((*jvm)->GetEnv(jvm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) {
		if ((*jvm)->AttachCurrentThread(jvm, &env, NULL) != JNI_OK) return NULL;
		attached = 1;
	}
	char *id = NULL;
	if ((*env)->PushLocalFrame(env, 16) == 0) {
		id = androidIDCall(env, (jobject)ctxPtr);
		if ((*env)->ExceptionCheck(env)) (*env)->ExceptionClear(env);
		(*env)->PopLocalFrame(env, NULL);
	} else {
		(*env)->ExceptionClear(env);
	}
	if (attached) (*jvm)->DetachCurrentThread(jvm);
	return id;
}
*/
import "C"

import (
	"encoding/json"
	"os"
	"runtime"
	"strconv"
	"unsafe"

	"github.com/0magnet/gio/app"

	"github.com/skycoin/skywire/pkg/logging"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// androidDeviceExport gives the visor in this process the device's identity
// for its survey. Without the id the reward system cannot tell phones apart.
func androidDeviceExport() {
	id := androidID()
	if id == "" {
		logging.MustGetLogger("android_device").Warn("Could not read ANDROID_ID. This visor cannot earn rewards.")
	}
	sdk, _ := strconv.Atoi(androidProperty("ro.build.version.sdk")) //nolint:errcheck // 0 when unknown
	device, err := json.Marshal(map[string]any{
		"android_id":       id,
		"manufacturer":     androidProperty("ro.product.manufacturer"),
		"brand":            androidProperty("ro.product.brand"),
		"model":            androidProperty("ro.product.model"),
		"device":           androidProperty("ro.product.device"),
		"product":          androidProperty("ro.product.name"),
		"board":            androidProperty("ro.product.board"),
		"hardware":         androidProperty("ro.hardware"),
		"fingerprint":      androidProperty("ro.build.fingerprint"),
		"soc_manufacturer": androidProperty("ro.soc.manufacturer"),
		"soc_model":        androidProperty("ro.soc.model"),
		"release":          androidProperty("ro.build.version.release"),
		"sdk":              sdk,
	})
	if err != nil {
		return
	}
	_ = os.Setenv(visorconfig.AndroidDeviceEnv, string(device)) //nolint:errcheck // the name is valid
}

// androidID is Settings.Secure.ANDROID_ID, fixed per device, user and signing key.
func androidID() string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	id := C.androidIDRead(C.uintptr_t(app.JavaVM()), C.uintptr_t(app.AppContext()))
	if id == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(id))
	return C.GoString(id)
}

// androidProperty is the system property android.os.Build reads the same field from.
func androidProperty(name string) string {
	cName := C.CString(name)
	defer C.free(unsafe.Pointer(cName))
	var value [C.PROP_VALUE_MAX]C.char
	C.__system_property_get(cName, &value[0])
	return C.GoString(&value[0])
}
