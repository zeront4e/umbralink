//go:build android

/*
 * Background keep-alive for umbralink on Android.
 *
 * The entry points take no arguments. The JavaVM is discovered at runtime
 * via JNI_GetCreatedJavaVMs (exported by libart.so) and the calling Go
 * thread is attached to it if it is not already attached. The Context used
 * for all system calls is the Application context, obtained through the
 * hidden android.app.ActivityThread class. Direct JNI calls bypass the
 * hidden-API enforcement that applies to Java/reflection code, which is
 * exactly what we rely on for the @hide members (ActivityThread,
 * WakeLock.setReferencePermission, WakeLock.setReferenceCounted).
 *
 * All state is process-wide and the entry points are not reentrant; the Go
 * side serializes calls with a mutex.
 */

#include <android/log.h>
#include <dlfcn.h>
#include <errno.h>
#include <jni.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <unistd.h>

/* __system_property_get is a private libandroid API; NDK r26+ no longer
 * ships android/system_properties.h, so declare what we need directly. */
#define PROP_VALUE_MAX 92 /* from the removed header */
extern int __system_property_get(const char *name, char *value);

#define LOG_TAG "umbralink-keepalive"
#define LOGI(...) __android_log_print(ANDROID_LOG_INFO, LOG_TAG, __VA_ARGS__)
#define LOGW(...) __android_log_print(ANDROID_LOG_WARN, LOG_TAG, __VA_ARGS__)

/* --- JNI plumbing ------------------------------------------------------ */

typedef jint (*jni_get_created_vms_fn)(JavaVM **vms, int n, int *count);

/* get_jvm_maps scans /proc/self/maps for the loaded libart.so and dlopens
 * it (RTLD_NOLOAD, so the already-running runtime is located, never a
 * second copy). On current Android the app's isolated linker namespace no
 * longer resolves libart.so by name or by the well-known absolute paths,
 * but the kernel's view of the process always shows the path the runtime was
 * actually mapped from, so this finds it where the dlopen attempts fail. */
static JavaVM *get_jvm_maps(jni_get_created_vms_fn *get_out) {
	FILE *f = fopen("/proc/self/maps", "r");

	if (f == NULL) {
		LOGW("maps: cannot open /proc/self/maps (errno=%d)", errno);
		return NULL;
	}

	char line[1024];
	char paths[4][512];
	int n = 0;

	while (fgets(line, sizeof line, f)) {
		char *name = strstr(line, "libart.so");

		if (name == NULL) {
			continue;
		}

		/* the mapped path is the last field of the line */
		char *sp = strrchr(line, ' ');

		if (sp == NULL || sp >= name) {
			continue;
		}

		const char *path = sp + 1;

		/* fgets keeps the trailing newline; strip it so dlopen/strcmp see
		 * the real path. */
		char clean[512];

		snprintf(clean, sizeof clean, "%s", sp + 1);

		char *nl = strpbrk(clean, "\r\n");

		if (nl != NULL) {
			*nl = '\0';
		}

		path = clean;

		int dup = 0;

		for (int i = 0; i < n; i++) {
			if (strcmp(paths[i], path) == 0) {
				dup = 1;
				break;
			}
		}

		if (!dup && n < 4) {
			snprintf(paths[n], sizeof paths[0], "%s", path);
			n++;
		}
	}

	fclose(f);

	if (n == 0) {
		LOGW("maps: no libart.so mapping found in /proc/self/maps");
		return NULL;
	}

	for (int i = 0; i < n; i++) {
		LOGI("maps: candidate libart path[%d]=%s", i, paths[i]);
	}

	for (int i = 0; i < n; i++) {
		void *h = dlopen(paths[i], RTLD_NOW | RTLD_NOLOAD);

		if (h == NULL) {
			LOGW("maps: dlopen(NOLOAD) %s failed (errno=%d)", paths[i], errno);
			continue;
		}

		jni_get_created_vms_fn get =
			(jni_get_created_vms_fn)dlsym(h, "JNI_GetCreatedJavaVMs");

		if (get == NULL) {
			LOGW("maps: dlsym JNI_GetCreatedJavaVMs NULL for %s", paths[i]);
			dlclose(h);
			continue;
		}

		int count = 0;
		JavaVM *vm = NULL;

		if (get(&vm, 1, &count) == JNI_OK && vm != NULL) {
			LOGI("located the JavaVM via %s", paths[i]);
			*get_out = get;
			dlclose(h);
			return vm;
		}

		LOGW("maps: JNI_GetCreatedJavaVMs rc!=OK or NULL vm for %s (count=%d)",
			paths[i], count);
		dlclose(h);
	}

	return NULL;
}

/* get_jvm_elf is the last-resort discovery: on current Android the app's
 * isolated linker namespace cannot dlopen libart.so at all (RTLD_NOLOAD
 * returns ENOENT even though the kernel shows it mapped at
 * /apex/com.android.art/lib64/libart.so), because the runtime lives in a
 * different linker namespace than our .so. But the runtime is mapped
 * readably in our own address space, so we locate JNI_GetCreatedJavaVMs by
 * reading libart.so's ELF symbol table directly from that mapped memory -
 * no dlfcn, no file access, no namespace boundary crossed.
 *
 * The procedure:
 *   1. /proc/self/maps gives every libart.so mapping as (start, file offset).
 *      The mapping with file offset 0 starts at (load_base + p_vaddr of the
 *      first PT_LOAD), which pins down the image's load base.
 *   2. The ELF header, program headers, .dynamic, .dynsym and .dynstr are
 *      all readable at load_base + <their p_vaddr>.
 *   3. Walking .dynsym, the symbol named JNI_GetCreatedJavaVMs has st_value
 *      (an image-relative address); load_base + st_value is the real address
 *      of the function, which we call to obtain the JavaVM. */
typedef struct {
	unsigned char e_ident[16];
	unsigned short e_type;
	unsigned short e_machine;
	unsigned int e_version;
	unsigned long long e_entry;
	unsigned long long e_phoff;
	unsigned long long e_shoff;
	unsigned int e_flags;
	unsigned short e_ehsize;
	unsigned short e_phentsize;
	unsigned short e_phnum;
	unsigned short e_shentsize;
	unsigned short e_shnum;
	unsigned short e_shstrndx;
} art_ehdr_t;

typedef struct {
	unsigned int p_type;
	unsigned int p_flags;
	unsigned long long p_offset;
	unsigned long long p_vaddr;
	unsigned long long p_paddr;
	unsigned long long p_filesz;
	unsigned long long p_memsz;
	unsigned long long p_align;
} art_phdr_t;

typedef struct {
	unsigned long long d_tag;
	unsigned long long d_val;
} art_dyn_t;

typedef struct {
	unsigned int st_name;
	unsigned char st_info;
	unsigned char st_other;
	unsigned short st_shndx;
	unsigned long long st_value;
	unsigned long long st_size;
} art_sym_t;

#define ART_PT_LOAD 1
#define ART_PT_DYNAMIC 2
#define ART_DT_NULL 0
#define ART_DT_STRTAB 5
#define ART_DT_SYMTAB 6
#define ART_DT_STRSZ 10
#define ART_ELFCLASS64 2
#define ART_ELFDATA2LSB 1

static JavaVM *get_jvm_elf(jni_get_created_vms_fn *get_out) {
	/* Collect every libart.so mapping (start, file offset) from the kernel. */
	FILE *f = fopen("/proc/self/maps", "r");

	if (f == NULL) {
		LOGW("elf: cannot open /proc/self/maps (errno=%d)", errno);
		return NULL;
	}

	int nm = 0;
	unsigned long long zero_start = 0;
	int have_zero = 0;
	unsigned long long max_end = 0;

	char line[1024];

	while (fgets(line, sizeof line, f) && nm < 256) {
		if (strstr(line, "libart.so") == NULL) {
			continue;
		}

		unsigned long long s = 0, e = 0, off = 0;

		if (sscanf(line, "%llx-%llx %*s %llx", &s, &e, &off) != 3) {
			continue;
		}

		nm++;

		if (off == 0) {
			zero_start = s;
			have_zero = 1;
		}

		if (e > max_end) {
			max_end = e;
		}
	}

	fclose(f);

	if (nm == 0 || !have_zero) {
		LOGW("elf: no libart.so mapping with file offset 0 (nm=%d)", nm);
		return NULL;
	}

	/* Read the ELF header from the offset-0 mapping and verify it. */
	const art_ehdr_t *eh = (const art_ehdr_t *)zero_start;

	if (memcmp(eh->e_ident, "\x7f" "ELF", 4) != 0 ||
		eh->e_ident[4] != ART_ELFCLASS64 ||
		eh->e_ident[5] != ART_ELFDATA2LSB) {
		LOGW("elf: offset-0 mapping is not a 64-bit little-endian ELF header");
		return NULL;
	}

	/* Walk the program headers. We need the first PT_LOAD's p_vaddr (to pin
	 * the load base) and the PT_DYNAMIC segment (to find .dynamic). The
	 * header array must lie entirely inside the mapped image: the counts and
	 * strides come from the (trusted, but still binary) ELF header, so a
	 * corrupt e_phoff/e_phnum would otherwise walk past the mapping. */
	const unsigned long long ph_span = max_end - zero_start;

	if (eh->e_phentsize != sizeof(art_phdr_t)) {
		LOGW("elf: unexpected program header entry size %u (want %lu)",
		     eh->e_phentsize, (unsigned long)sizeof(art_phdr_t));
		return NULL;
	}

	{
		unsigned long long ph_bytes =
			(unsigned long long)eh->e_phnum * (unsigned long long)eh->e_phentsize;

		if (eh->e_phoff > ph_span || ph_bytes > ph_span - eh->e_phoff) {
			LOGW("elf: program header array (off=0x%llx, %u entries) lies outside the mapping",
			     (unsigned long long)eh->e_phoff, eh->e_phnum);
			return NULL;
		}
	}

	const art_phdr_t *ph = (const art_phdr_t *)(zero_start + eh->e_phoff);
	unsigned long long first_load_vaddr = 0;
	int have_first_load = 0;
	unsigned long long dyn_vaddr = 0;
	int have_dyn = 0;

	for (unsigned int i = 0; i < eh->e_phnum; i++) {
		if (ph[i].p_type == ART_PT_LOAD && !have_first_load) {
			first_load_vaddr = ph[i].p_vaddr;
			have_first_load = 1;
		}

		if (ph[i].p_type == ART_PT_DYNAMIC) {
			dyn_vaddr = ph[i].p_vaddr;
			have_dyn = 1;
		}
	}

	if (!have_first_load || !have_dyn) {
		LOGW("elf: missing PT_LOAD or PT_DYNAMIC (phnum=%u)", eh->e_phnum);
		return NULL;
	}

	/* first_load_vaddr must not exceed zero_start: the load base is
	 * zero_start - first_load_vaddr, and anything else would wrap around
	 * and every image-relative check below would be meaningless. */
	if (first_load_vaddr > zero_start) {
		LOGW("elf: first PT_LOAD vaddr 0x%llx exceeds the image start",
		     (unsigned long long)first_load_vaddr);
		return NULL;
	}

	const unsigned long long load_base = zero_start - first_load_vaddr;

	/* The total span of the mapped image, relative to the load base.
	 * Every image-relative address we read from the binary (the dynamic
	 * section, the symbol table, the string table) must fall inside it. */
	const unsigned long long span = max_end - load_base;

	LOGI("elf: zero_start=0x%llx first_load_vaddr=0x%llx dyn_vaddr=0x%llx "
	     "load_base=0x%llx",
	     (unsigned long long)zero_start, (unsigned long long)first_load_vaddr,
	     (unsigned long long)dyn_vaddr, (unsigned long long)load_base);

	/* Walk .dynamic for DT_SYMTAB / DT_STRTAB / DT_STRSZ. The section
	 * address comes from the binary, so it must lie inside the mapping
	 * span before it is dereferenced. */
	if (dyn_vaddr > span ||
	    dyn_vaddr + 128u * sizeof(art_dyn_t) > span) {
		LOGW("elf: .dynamic (vaddr 0x%llx) lies outside the mapping span",
		     (unsigned long long)dyn_vaddr);
		return NULL;
	}

	const art_dyn_t *dyn = (const art_dyn_t *)(load_base + dyn_vaddr);
	unsigned long long sym_vaddr = 0, str_vaddr = 0;
	unsigned long long str_sz = 0;

	for (int i = 0; i < 128; i++) {
		if (dyn[i].d_tag == ART_DT_NULL) {
			break;
		}

		if (dyn[i].d_tag == ART_DT_SYMTAB) {
			sym_vaddr = dyn[i].d_val;
		} else if (dyn[i].d_tag == ART_DT_STRTAB) {
			str_vaddr = dyn[i].d_val;
		} else if (dyn[i].d_tag == ART_DT_STRSZ) {
			str_sz = dyn[i].d_val;
		}
	}

	if (sym_vaddr == 0 || str_vaddr == 0 || str_sz == 0) {
		LOGW("elf: .dynamic did not yield DT_SYMTAB/DT_STRTAB/DT_STRSZ");
		return NULL;
	}

	/* The table addresses and the string-table size come from the binary;
	 * both tables must lie entirely inside the mapping span before they
	 * are dereferenced. */
	if (sym_vaddr > span ||
	    str_vaddr > span ||
	    str_sz > span - str_vaddr) {
		LOGW("elf: symbol/string tables (sym 0x%llx, str 0x%llx, strsz 0x%llx) "
		     "lie outside the mapping span",
		     (unsigned long long)sym_vaddr, (unsigned long long)str_vaddr,
		     (unsigned long long)str_sz);
		return NULL;
	}

	const art_sym_t *symtab = (const art_sym_t *)(load_base + sym_vaddr);
	const char *strtab = (const char *)(load_base + str_vaddr);

	/* The symbol count can't be read from a section header (the linker
	 * does not map section headers for a loaded .so), so bound the walk by
	 * the .dynsym→.dynstr gap, which is always at least as large as the
	 * real count. The gap is only an upper bound - .dynstr does not always
	 * directly follow .dynsym (libart leaves a gap) - which is fine: we
	 * just compare names, and a garbage entry beyond the real table has a
	 * st_name out of range or a non-matching name.
	 *
	 * Crucially, the first entry of .dynsym is the canonical null symbol
	 * (all zero), so an all-zero entry must NOT be treated as the end of
	 * the table - that would stop the walk before reaching the real
	 * exports. We stop only on reaching the gap, and skip entries whose
	 * name index is out of range. */
	unsigned long long max_syms =
		(str_vaddr > sym_vaddr ? str_vaddr - sym_vaddr : 0) / sizeof(art_sym_t);

	if (max_syms > 100000) {
		max_syms = 100000;
	}

	/* And the walk must never run past the mapped image: the symbol
	 * entries themselves (not just their names) have to fit in the span. */
	{
		unsigned long long span_syms = (span - sym_vaddr) / sizeof(art_sym_t);

		if (max_syms > span_syms) {
			max_syms = span_syms;
		}
	}

	/* Any real symbol value maps to a byte inside the libart image; the
	 * highest mapped end from /proc/self/maps pins the bound so a bogus
	 * entry can never be called as a function. */
	const unsigned long long image_end = max_end;

	for (unsigned long long i = 0; i < max_syms; i++) {
		if (symtab[i].st_name >= str_sz) {
			continue;
		}

		if (strcmp(strtab + symtab[i].st_name, "JNI_GetCreatedJavaVMs") != 0) {
			continue;
		}

		unsigned long long target = load_base + symtab[i].st_value;

		if (target <= load_base || target >= image_end) {
			LOGW("elf: JNI_GetCreatedJavaVMs value 0x%llx out of the image span "
			     "(0x%llx..0x%llx)",
			     (unsigned long long)symtab[i].st_value, (unsigned long long)load_base,
			     (unsigned long long)image_end);
			return NULL;
		}

		jni_get_created_vms_fn get = (jni_get_created_vms_fn)target;

		int count = 0;
		JavaVM *vm = NULL;

		if (get(&vm, 1, &count) == JNI_OK && vm != NULL) {
			LOGI("located the JavaVM via ELF symbol table (base=0x%llx, sym=%d)",
			     (unsigned long long)load_base, (int)i);
			*get_out = get;
			return vm;
		}

		LOGW("elf: JNI_GetCreatedJavaVMs found but call failed (count=%d)", count);
		return NULL;
	}

	LOGW("elf: JNI_GetCreatedJavaVMs not present in libart .dynsym");
	return NULL;
}

/* get_jvm_locked locates the running JavaVM. The canonical entry point,
 * JNI_GetCreatedJavaVMs, is exported by libart.so. From the APK's isolated
 * class loader namespace, dlsym(RTLD_DEFAULT, ...) often cannot see it and
 * dlopen("libart.so", RTLD_NOLOAD) finds nothing, so we fall back to the
 * known absolute locations of libart.so across Android versions, then to the
 * kernel's view of the process (/proc/self/maps), and finally to reading
 * libart.so's ELF symbol table directly from mapped memory.
 * All of this is best-effort: the keep-alive features simply no-op when the
 * JavaVM cannot be found, so a failure here must never abort the process.
 *
 * Note: we cannot hook JNI_OnLoad to capture the JavaVM directly - the Fyne
 * driver already defines JNI_OnLoad and both are linked into the same .so. */
static JavaVM *get_jvm_locked(void) {
	static JavaVM *vm = NULL;

	if (vm != NULL) {
		return vm;
	}

	jni_get_created_vms_fn get =
		(jni_get_created_vms_fn)dlsym(RTLD_DEFAULT, "JNI_GetCreatedJavaVMs");

	const char *libart_paths[] = {
		"libart.so",
		"/apex/com.android.art/lib64/libart.so",
		"/system/lib64/libart.so",
	};

	for (int i = 0; get == NULL && i < 3; i++) {
		/* RTLD_NOLOAD: only succeed if this exact library is already loaded,
		 * so we never pull in a second, empty copy of the runtime. */
		void *h = dlopen(libart_paths[i], RTLD_NOW | RTLD_NOLOAD);

		if (h != NULL) {
			get = (jni_get_created_vms_fn)dlsym(h, "JNI_GetCreatedJavaVMs");

			if (get != NULL) {
				LOGI("libart located via dlopen %s", libart_paths[i]);
			}
		} else {
			LOGW("dlopen(NOLOAD) %s failed (errno=%d)", libart_paths[i], errno);
		}
	}

	if (get == NULL) {
		jni_get_created_vms_fn map_get = NULL;

		vm = get_jvm_maps(&map_get);

		if (vm != NULL) {
			return vm;
		}
	}

	if (get == NULL) {
		jni_get_created_vms_fn elf_get = NULL;

		vm = get_jvm_elf(&elf_get);

		if (vm != NULL) {
			return vm;
		}
	}

	if (get == NULL) {
		LOGW("JNI_GetCreatedJavaVMs not found");
		return NULL;
	}

	int count = 0;

	if (get(&vm, 1, &count) != JNI_OK || vm == NULL) {
		vm = NULL;
		LOGW("no running JavaVM found");
	}
	return vm;
}

/* get_jvm is the thread-safe wrapper: the cached JavaVM is written by the
 * first caller, and the keep-alive entry points may race with the camera
 * capture (which runs on its own goroutine). */
static JavaVM *get_jvm(void) {
	static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;

	pthread_mutex_lock(&mu);

	JavaVM *vm = get_jvm_locked();

	pthread_mutex_unlock(&mu);

	return vm;
}

/* ka_env obtains a JNIEnv for the current thread, attaching it if needed.
 * was_attached reports whether this call attached the thread, so the
 * caller can detach it again (we must not detach threads that were
 * already attached, e.g. the Android main thread). */
static JNIEnv *ka_env(JavaVM **out_vm, int *was_attached) {
	JavaVM *vm = get_jvm();

	if (vm == NULL) {
		return NULL;
	}

	*out_vm = vm;

	JNIEnv *env = NULL;

	if ((*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6) == JNI_OK && env != NULL) {
		*was_attached = 0;
		return env;
	}

	if ((*vm)->AttachCurrentThread(vm, &env, NULL) == JNI_OK && env != NULL) {
		*was_attached = 1;
		return env;
	}

	LOGW("could not obtain a JNIEnv for the current thread");

	return NULL;
}

static void ka_done(JavaVM *vm, JNIEnv *env, int was_attached) {
	if (vm != NULL && env != NULL && was_attached) {
		(*vm)->DetachCurrentThread(vm);
	}
}

/* --- helpers (mirror the Fyne mobile driver's find_class/find_method) -- */

static jclass find_class(JNIEnv *env, const char *name) {
	jclass c = (*env)->FindClass(env, name);

	if (c == NULL) {
		(*env)->ExceptionClear(env);
	}

	return c;
}

/* find_method looks up an instance method. On failure it prints the pending
 * exception (via ExceptionDescribe, which is safe to call with one pending)
 * and clears it - on a debuggable build CheckJNI is enabled, so leaving that
 * exception pending into a subsequent JNI call is a fatal abort. */
static jmethodID find_method(JNIEnv *env, jclass c, const char *name, const char *sig) {
	jmethodID m = (*env)->GetMethodID(env, c, name, sig);

	if (m == NULL) {
		LOGW("find_method %s%s failed:", name, sig);

		(*env)->ExceptionDescribe(env);

		(*env)->ExceptionClear(env);
	}

	return m;
}

/* app_context returns the application context via the hidden
 * ActivityThread.currentActivityThread().getApplication() call. The result
 * is a local reference valid for the duration of the enclosing call. */
static jobject app_context(JNIEnv *env) {
	jclass atClass = find_class(env, "android/app/ActivityThread");

	if (atClass == NULL) {
		return NULL;
	}

	jmethodID current = (*env)->GetStaticMethodID(env, atClass, "currentActivityThread",
		"()Landroid/app/ActivityThread;");

	if (current == NULL) {
		(*env)->ExceptionClear(env);
		(*env)->DeleteLocalRef(env, atClass);
		return NULL;
	}

	jobject thread = (*env)->CallStaticObjectMethod(env, atClass, current);

	(*env)->ExceptionClear(env);
	(*env)->DeleteLocalRef(env, atClass);

	if (thread == NULL) {
		return NULL;
	}

	jclass thrClass = (*env)->GetObjectClass(env, thread);

	jmethodID getApp = thrClass == NULL ? NULL :
		find_method(env, thrClass, "getApplication", "()Landroid/app/Application;");

	if (thrClass != NULL) {
		(*env)->DeleteLocalRef(env, thrClass);
	}

	if (getApp == NULL) {
		(*env)->ExceptionClear(env);
		(*env)->DeleteLocalRef(env, thread);
		return NULL;
	}

	jobject app = (*env)->CallObjectMethod(env, thread, getApp);

	(*env)->ExceptionClear(env);
	(*env)->DeleteLocalRef(env, thread);

	return app;
}

/* --- wake lock --------------------------------------------------------- */

static jobject g_wakelock = NULL; /* global ref while the session is live */

static void release_wakelock(JNIEnv *env) {
	if (g_wakelock == NULL) {
		return;
	}

	jclass wlClass = find_class(env, "android/os/PowerManager$WakeLock");

	if (wlClass != NULL) {
		jmethodID release = find_method(env, wlClass, "release", "()V");

		if (release != NULL) {
			(*env)->CallVoidMethod(env, g_wakelock, release);
			(*env)->ExceptionClear(env);
		}

		(*env)->DeleteLocalRef(env, wlClass);
	}

	(*env)->DeleteGlobalRef(env, g_wakelock);

	g_wakelock = NULL;

	LOGI("wake lock released");
}

/* acquire_wakelock takes an uncounted PARTIAL_WAKE_LOCK referencing the
 * WAKE_LOCK permission (which the manifest declares), so the lock is
 * released by an explicit release() call rather than by counting. */
static jobject acquire_wakelock_inner(JNIEnv *env, jobject ctx) {
	jobject pm = NULL;

	jclass ctxClass = find_class(env, "android/content/Context");

	if (ctxClass != NULL) {
		jmethodID getSys = find_method(env, ctxClass, "getSystemService",
			"(Ljava/lang/String;)Ljava/lang/Object;");

		jstring power = (*env)->NewStringUTF(env, "power" /* Context.POWER_SERVICE */);

		if (getSys != NULL && power != NULL) {
			pm = (*env)->CallObjectMethod(env, ctx, getSys, power);
			(*env)->ExceptionClear(env);
		}

		if (power != NULL) {
			(*env)->DeleteLocalRef(env, power);
		}

		(*env)->DeleteLocalRef(env, ctxClass);
	}

	jclass pmClass = find_class(env, "android/os/PowerManager");
	jobject wl = NULL;

	if (pm != NULL && pmClass != NULL) {
		jmethodID newLock = find_method(env, pmClass, "newWakeLock",
			"(ILjava/lang/String;)Landroid/os/PowerManager$WakeLock;");

		jstring tag = (*env)->NewStringUTF(env, "umbralink:session");

		if (newLock != NULL && tag != NULL) {
			wl = (*env)->CallObjectMethod(env, pm, newLock,
				1 /* PowerManager.PARTIAL_WAKE_LOCK */, tag);

			(*env)->ExceptionClear(env);
		}

		if (tag != NULL) {
			(*env)->DeleteLocalRef(env, tag);
		}

		(*env)->DeleteLocalRef(env, pmClass);
	}

	jclass wlClass = find_class(env, "android/os/PowerManager$WakeLock");

	if (wl == NULL || wlClass == NULL) {
		if (wlClass != NULL) {
			(*env)->DeleteLocalRef(env, wlClass);
		}

		return NULL;
	}

	jmethodID setPerm = find_method(env, wlClass, "setReferencePermission",
		"(Ljava/lang/String;)Landroid/os/PowerManager$WakeLock;");

	jmethodID setCounted = find_method(env, wlClass, "setReferenceCounted",
		"(Z)Landroid/os/PowerManager$WakeLock;");

	jmethodID acquire = find_method(env, wlClass, "acquire", "()V");

	jstring perm = (*env)->NewStringUTF(env, "android.permission.WAKE_LOCK");

	if (setPerm != NULL && perm != NULL) {
		jobject t = (*env)->CallObjectMethod(env, wl, setPerm, perm);

		(*env)->ExceptionClear(env);

		if (t != NULL) {
			wl = t;
		}
	}

	if (perm != NULL) {
		(*env)->DeleteLocalRef(env, perm);
	}

	if (setCounted != NULL) {
		jobject t = (*env)->CallObjectMethod(env, wl, setCounted, 0);

		(*env)->ExceptionClear(env);

		if (t != NULL) {
			wl = t;
		}
	}

	(*env)->DeleteLocalRef(env, wlClass);

	if (acquire == NULL) {
		return NULL;
	}

	(*env)->CallVoidMethod(env, wl, acquire);
	(*env)->ExceptionClear(env);

	LOGI("wake lock acquired");

	return (*env)->NewGlobalRef(env, wl);
}

static jobject acquire_wakelock(JNIEnv *env, jobject ctx) {
	if ((*env)->PushLocalFrame(env, 64) != 0) {
		return NULL;
	}

	jobject result = acquire_wakelock_inner(env, ctx);

	(*env)->PopLocalFrame(env, NULL);

	return result;
}

/* --- battery optimization ---------------------------------------------- */

/* request_battery_exemption launches the system "ignore battery
 * optimizations" dialog for this package, once per process, on API 23+. */
static void request_battery_exemption_inner(JNIEnv *env, jobject ctx) {
	static int s_battery_asked = 0;

	if (s_battery_asked) {
		return;
	}

	s_battery_asked = 1;

	char sdk[PROP_VALUE_MAX + 1];

	__system_property_get("ro.build.version.sdk", sdk);

	if (atoi(sdk) < 23) {
		return;
	}

	jclass ctxClass = find_class(env, "android/content/Context");

	if (ctxClass == NULL) {
		return;
	}

	jstring pkg = NULL;

	jmethodID getPkg = find_method(env, ctxClass, "getPackageName", "()Ljava/lang/String;");

	if (getPkg != NULL) {
		pkg = (jstring)(*env)->CallObjectMethod(env, ctx, getPkg);
		(*env)->ExceptionClear(env);
	}

	jobject pm = NULL;

	jmethodID getSys = find_method(env, ctxClass, "getSystemService",
		"(Ljava/lang/String;)Ljava/lang/Object;");

	jstring power = (*env)->NewStringUTF(env, "power" /* Context.POWER_SERVICE */);

	if (getSys != NULL && power != NULL) {
		pm = (*env)->CallObjectMethod(env, ctx, getSys, power);
		(*env)->ExceptionClear(env);
	}

	if (power != NULL) {
		(*env)->DeleteLocalRef(env, power);
	}

	if (pm == NULL) {
		(*env)->DeleteLocalRef(env, ctxClass);
		return;
	}

	jclass pmClass = find_class(env, "android/os/PowerManager");

	if (pmClass == NULL) {
		(*env)->DeleteLocalRef(env, ctxClass);
		return;
	}

	jmethodID ignoring = find_method(env, pmClass, "isIgnoringBatteryOptimizations",
		"(Ljava/lang/String;)Z");

	if (ignoring != NULL && pkg != NULL &&
		(*env)->CallBooleanMethod(env, pm, ignoring, pkg)) {
		(*env)->ExceptionClear(env);

		if (pkg != NULL) {
			(*env)->DeleteLocalRef(env, pkg);
		}

		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, pmClass);

		LOGI("already exempt from battery optimizations");

		return;
	}

	(*env)->ExceptionClear(env);

	jclass intentClass = find_class(env, "android/content/Intent");
	jobject intent = NULL;

	if (intentClass != NULL) {
		jmethodID intentInit = find_method(env, intentClass, "<init>", "(Ljava/lang/String;)V");

		jstring action = (*env)->NewStringUTF(env,
			"android.os.action.REQUEST_IGNORE_BATTERY_OPTIMIZATIONS");

		if (intentInit != NULL && action != NULL) {
			intent = (*env)->NewObject(env, intentClass, intentInit, action);
			(*env)->ExceptionClear(env);
		}

		if (action != NULL) {
			(*env)->DeleteLocalRef(env, action);
		}

		if (intent != NULL && pkg != NULL) {
			jmethodID putExtra = find_method(env, intentClass, "putExtra",
				"(Ljava/lang/String;Ljava/lang/String;)Landroid/content/Intent;");

			jstring extraPkg = (*env)->NewStringUTF(env,
				"android.provider.extra.PACKAGE_NAME" /* Settings.EXTRA_PACKAGE_NAME */);

			if (putExtra != NULL && extraPkg != NULL) {
				(*env)->CallObjectMethod(env, intent, putExtra, extraPkg, pkg);
				(*env)->ExceptionClear(env);
			}

			if (extraPkg != NULL) {
				(*env)->DeleteLocalRef(env, extraPkg);
			}

			jmethodID addFlags = find_method(env, intentClass, "addFlags",
				"(I)Landroid/content/Intent;");

			if (addFlags != NULL) {
				/* Starting from a non-Activity context requires this. */
				(*env)->CallObjectMethod(env, intent, addFlags,
					0x10000000 /* Intent.FLAG_ACTIVITY_NEW_TASK */);

				(*env)->ExceptionClear(env);
			}
		}

		(*env)->DeleteLocalRef(env, intentClass);
	}

	jmethodID startActivity = find_method(env, ctxClass, "startActivity",
		"(Landroid/content/Intent;)V");

	if (intent != NULL && startActivity != NULL) {
		(*env)->CallVoidMethod(env, ctx, startActivity, intent);
		(*env)->ExceptionClear(env);
		LOGI("requested battery-optimization exemption");
	}

	if (pkg != NULL) {
		(*env)->DeleteLocalRef(env, pkg);
	}

	(*env)->DeleteLocalRef(env, ctxClass);
	(*env)->DeleteLocalRef(env, pmClass);
}


static void request_battery_exemption(JNIEnv *env, jobject ctx) {
	if ((*env)->PushLocalFrame(env, 64) != 0) {
		return;
	}

	request_battery_exemption_inner(env, ctx);

	(*env)->PopLocalFrame(env, NULL);
}

/* --- camera capture ----------------------------------------------------
 *
 * ka_camera_capture asks the system camera to capture a photo and writes the
 * result to out_path. The capture intent is launched from the app's own
 * process and context, not via the shell's `am` binary: current Android
 * rejects the shell launch with a SecurityException, because `am` presents
 * itself to the activity manager as the shell package running under the
 * app's uid - an identity mismatch that is denied outright (the camera app
 * never starts and no permission prompt is shown).
 *
 * The image is handed back through a fresh MediaStore entry in
 * Pictures/umbralink (a previous run's captures are cleared first): the
 * insert() return value is the item's content URI, passed to the camera as
 * EXTRA_OUTPUT (a Uri, carried through the putExtra(String, Parcelable)
 * overload). The camera is granted read/write access to the item through the
 * intent's clip data (ClipData.newRawUri): the
 * FLAG_GRANT_READ|WRITE_URI_PERMISSION grants reach only the intent's data
 * and clip-data Uris - never the EXTRAs - and the intent's *data* cannot be
 * used because the camera's IMAGE_CAPTURE filter is action-only, so any data
 * makes the intent unresolvable. Clip data is not part of intent resolution,
 * so the grant reaches the item while the filter still matches. Before the
 * launch, the app pre-materializes the item's backing file (openOutputStream
 * + immediate close, zero bytes): the camera app cannot materialize an item
 * that has no file of its own and fails the capture ("cannot save image")
 * instead. The image is read back through the same URI - no storage
 * permission of our own.
 * Completion is detected by probing the item's input stream for bytes, then
 * waiting until the stream's measured size is stable across consecutive
 * probes before the full read-back (the MediaStore "size" column is rejected
 * by this device's MediaProvider strict grammar, so the size cannot be
 * queried and is measured by reading).
 */

#define CAM_FLAG_NEW_TASK 0x10000000 /* Intent.FLAG_ACTIVITY_NEW_TASK */
#define CAM_FLAG_GRANT_URI 0x0000C000 /* GRANT_READ|WRITE_URI_PERMISSION */

/* cam_exception renders the pending Java exception as "prefix: Class: msg"
 * into err (and clears the exception). */
static void cam_exception(JNIEnv *env, char *err, size_t errlen, const char *prefix) {
	jclass exc = (*env)->ExceptionOccurred(env);

	if (exc == NULL) {
		snprintf(err, errlen, "%s: no exception recorded", prefix);
		return;
	}

	/* ExceptionOccurred only returns a local reference to the pending
	 * exception - it is still pending. It must be cleared before any other
	 * JNI call (GetObjectClass below): on a debuggable build CheckJNI aborts
	 * the whole process (SIGABRT) if a call that does not tolerate a pending
	 * exception is made while one is still set. */
	(*env)->ExceptionClear(env);

	jclass cls = (*env)->GetObjectClass(env, exc);

	jstring nm = NULL, msg = NULL;

	if (cls != NULL) {
		jmethodID getName = find_method(env, cls, "getName", "()Ljava/lang/String;");

		if (getName != NULL) {
			nm = (jstring)(*env)->CallObjectMethod(env, exc, getName);
		}

		jmethodID getMsg = find_method(env, cls, "getMessage", "()Ljava/lang/String;");

		if (getMsg != NULL) {
			msg = (jstring)(*env)->CallObjectMethod(env, exc, getMsg);
		}

		(*env)->DeleteLocalRef(env, cls);
	}

	(*env)->ExceptionClear(env);

	const char *cn = nm != NULL ? (*env)->GetStringUTFChars(env, nm, NULL) : NULL;
	const char *cm = msg != NULL ? (*env)->GetStringUTFChars(env, msg, NULL) : NULL;

	if (cn != NULL && cm != NULL) {
		snprintf(err, errlen, "%s: %s: %s", prefix, cn, cm);
	} else {
		snprintf(err, errlen, "%s: %s", prefix, cn != NULL ? cn : "unknown exception");
	}

	if (nm != NULL && cn != NULL) {
		(*env)->ReleaseStringUTFChars(env, nm, cn);
	}

	if (msg != NULL && cm != NULL) {
		(*env)->ReleaseStringUTFChars(env, msg, cm);
	}

	if (nm != NULL) {
		(*env)->DeleteLocalRef(env, nm);
	}

	if (msg != NULL) {
		(*env)->DeleteLocalRef(env, msg);
	}

	(*env)->DeleteLocalRef(env, exc);
}

/* cam_capture_impl runs the capture; it returns 0 on success, -2 on failure
 * (a message in err). The caller owns the JNIEnv (ka_env/ka_done). */
static int cam_capture_impl_inner(JNIEnv *env, const char *out_path, int timeout_ms,
	char *err, size_t errlen) {

	jobject ctx = app_context(env);

	if (ctx == NULL) {
		snprintf(err, errlen, "could not obtain the application context");
		return -2;
	}

	/* The capture runs on a manually-attached goroutine, on which FindClass
	 * (and Class.forName and GetObjectClass) resolve android.* classes to
	 * shadow/incomplete copies: the class reports the correct name but only a
	 * partial method table, so GetMethodID misses many real methods (e.g.
	 * ContentValues.put(String,String) resolves while putString, the identical
	 * descriptor, does not; ContentUris.withId, Uri.parse and
	 * Bundle.putParcelable are absent). The lookup results are stable per
	 * call, so this code is built entirely from method lookups verified to
	 * resolve on-device (Intent.<init>(String), Intent.putExtra(String,String),
	 * Intent.addFlags(int), Context.startActivity(Intent)). See AGENTS.md
	 * "Android device gotchas".
	 *
	 * The heavy lifting is done by our own trampoline activity
	 * (io.umbralink.CameraCaptureActivity, see CameraCaptureActivity.java): it
	 * creates the MediaStore item, launches the system camera with
	 * startActivityForResult, receives the returned image, and writes the JPEG
	 * to out_path. This side only launches that activity by its private action
	 * and waits for out_path to appear. The trampoline lives in our own DEX, so
	 * its Java sees the full android.* method table and is not subject to the
	 * partial-method-table problem above. */
	jclass ctxClass = find_class(env, "android/content/Context");
	jclass intentClass = find_class(env, "android/content/Intent");

	if (ctxClass == NULL || intentClass == NULL) {
		snprintf(err, errlen, "Android runtime classes not found (Context, Intent)");
		return -2;
	}

	jmethodID intentInit = find_method(env, intentClass, "<init>", "(Ljava/lang/String;)V");
	jmethodID putExtraSS = find_method(env, intentClass, "putExtra",
		"(Ljava/lang/String;Ljava/lang/String;)Landroid/content/Intent;");
	jmethodID addFlags = find_method(env, intentClass, "addFlags",
		"(I)Landroid/content/Intent;");
	jmethodID startActivity = find_method(env, ctxClass, "startActivity",
		"(Landroid/content/Intent;)V");

	const struct {
		const char *name;
		jmethodID *slot;
	} check[] = {
		{"Intent.<init>", &intentInit}, {"Intent.putExtra(String,String)", &putExtraSS},
		{"Intent.addFlags", &addFlags}, {"Context.startActivity", &startActivity},
	};

	if (intentInit == NULL || putExtraSS == NULL || addFlags == NULL ||
		startActivity == NULL) {
		char missing[512] = "";

		for (size_t i = 0; i < sizeof check / sizeof check[0]; i++) {
			if (*check[i].slot == NULL) {
				if (missing[0] != '\0') {
					strcat(missing, ", ");
				}

				strcat(missing, check[i].name);
			}
		}

		LOGW("cam: missing method ids: [%s]", missing);
		snprintf(err, errlen, "Android runtime methods not found (Intent)");
		return -2;
	}

	/* Remove any stale output so the poll below only sees a fresh capture.
	 * The trampoline activity also writes a ".done" marker beside the image
	 * when it exits (capture or cancel); that is what lets a cancel return
	 * immediately instead of running the full timeout. */
	char done_path[1024];

	snprintf(done_path, sizeof done_path, "%s.done", out_path);

	unlink(out_path);

	unlink(done_path);

	/* Launch the trampoline activity by its private action. */
	jstring action = (*env)->NewStringUTF(env, "io.umbralink.action.CAMERA_CAPTURE");

	jobject intent = (*env)->NewObject(env, intentClass, intentInit, action);

	(*env)->ExceptionClear(env);

	if (intent == NULL) {
		snprintf(err, errlen, "could not create the camera capture intent");
		return -2;
	}

	jstring extraName = (*env)->NewStringUTF(env, "output");
	jstring extraVal = (*env)->NewStringUTF(env, out_path);

	(*env)->CallObjectMethod(env, intent, putExtraSS, extraName, extraVal);
	(*env)->ExceptionClear(env);

	/* NEW_TASK: starting from the (non-Activity) application context. */
	(*env)->CallObjectMethod(env, intent, addFlags, CAM_FLAG_NEW_TASK);
	(*env)->ExceptionClear(env);

	(*env)->CallVoidMethod(env, ctx, startActivity, intent);

	if ((*env)->ExceptionOccurred(env) != NULL) {
		cam_exception(env, err, errlen, "launch the camera capture activity");
		return -2;
	}

	LOGI("camera capture activity launched (output %s)", out_path);

	/* Wait for the trampoline activity. The image file appears once the
	 * camera's result is received and the JPEG is written (fully, before the
	 * ".done" marker), and the marker appears when the activity exits - with
	 * the image on a capture, without it when the user canceled (back
	 * button) or the camera was killed. Marker + existing image is treated
	 * as complete (the write is flushed before the marker); a marker with no
	 * image is a cancel and returns immediately (rc -3). The stability
	 * check across two consecutive polls and the timeout remain as
	 * backstops (the timeout covers the process-died case, where no marker
	 * is ever written). */
	struct timeval start;

	gettimeofday(&start, NULL);

	long long last_size = -1;

	int stable = 0;

	while (stable < 2) {
		struct stat st;

		int done = (stat(done_path, &st) == 0);

		if (stat(out_path, &st) == 0 && st.st_size > 0) {
			if (done) {
				LOGI("camera capture saved to %s", out_path);
				return 0;
			}

			if (st.st_size == last_size) {
				stable++;
			} else {
				stable = 0;
			}

			last_size = st.st_size;
		} else {
			if (done) {
				LOGI("camera capture canceled (done marker, no image)");
				snprintf(err, errlen, "camera capture was canceled");
				return -3;
			}

			stable = 0;
			last_size = -1;
		}

		struct timeval now;

		gettimeofday(&now, NULL);

		long long elapsed_ms =
			(long long)(now.tv_sec - start.tv_sec) * 1000 +
			(now.tv_usec - start.tv_usec) / 1000;

		if (elapsed_ms >= timeout_ms) {
			snprintf(err, errlen,
				"camera capture timed out: no image was received from the camera app (canceled, or the camera is unavailable)");
			return -2;
		}

		usleep(250 * 1000);
	}

	LOGI("camera capture saved to %s", out_path);

	return 0;
}

static int cam_capture_impl(JNIEnv *env, const char *out_path, int timeout_ms,
	char *err, size_t errlen) {
	if ((*env)->PushLocalFrame(env, 64) != 0) {
		snprintf(err, errlen, "out of JNI local references");
		return -2;
	}

	int rc = cam_capture_impl_inner(env, out_path, timeout_ms, err, errlen);

	(*env)->PopLocalFrame(env, NULL);

	return rc;
}

/* ka_camera_capture is the C entry point. It returns 0 on success, -1 when
 * the Android runtime (JavaVM) could not be located (the caller may fall
 * back to a shell-based launch), -3 when the camera round-trip ended without
 * an image (the user canceled), or -2 with a message in errbuf on any other
 * failure. */
int ka_camera_capture(const char *out_path, int timeout_ms, char *errbuf, size_t errbuf_len) {
	char err[512];

	err[0] = '\0';

	JavaVM *vm = NULL;

	int attached = 0;

	JNIEnv *env = ka_env(&vm, &attached);

	if (env == NULL) {
		return -1;
	}

	int rc = cam_capture_impl(env, out_path, timeout_ms, err, sizeof err);

	ka_done(vm, env, attached);

	if (rc != 0 && errbuf != NULL && errbuf_len > 0) {
		snprintf(errbuf, errbuf_len, "%s", err);
	}

	return rc;
}

/* --- open URL in the default browser -----------------------------------
 *
 * ka_open_url launches the OS default web browser for a URL: an
 * ACTION_VIEW intent with the URL as data, started from the app's own
 * context (the shell's `am` launch is denied by current Android for the
 * same identity-mismatch reason as the camera launch, see
 * cameraCaptureShell in platform/android.go).
 *
 * As with the camera launch, this runs on a manually-attached goroutine
 * whose android.* method tables are partial, so the intent is built from
 * method lookups that may or may not resolve: the preferred shape is
 * Intent(String action, String uriString), which parses the URI itself;
 * when that constructor is absent the fallback is Intent(String) plus
 * Uri.parse plus setData(Uri). All are tried, and the first shape whose
 * lookups resolve is used. */
#define VIEW_FLAG_NEW_TASK 0x10000000 /* Intent.FLAG_ACTIVITY_NEW_TASK */

static int open_url_impl(JNIEnv *env, const char *url, char *err, size_t errlen) {
	jobject ctx = app_context(env);

	if (ctx == NULL) {
		snprintf(err, errlen, "could not obtain the application context");
		return -2;
	}

	jclass ctxClass = find_class(env, "android/content/Context");
	jclass intentClass = find_class(env, "android/content/Intent");

	if (ctxClass == NULL || intentClass == NULL) {
		snprintf(err, errlen, "Android runtime classes not found (Context, Intent)");
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	jmethodID startActivity = find_method(env, ctxClass, "startActivity",
		"(Landroid/content/Intent;)V");

	jmethodID addFlags = find_method(env, intentClass, "addFlags",
		"(I)Landroid/content/Intent;");

	if (startActivity == NULL || addFlags == NULL) {
		LOGW("url: missing method ids (Intent.addFlags, Context.startActivity)");
		snprintf(err, errlen, "Android runtime methods not found (Intent)");
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	jstring action = (*env)->NewStringUTF(env, "android.intent.action.VIEW");
	jstring u = (*env)->NewStringUTF(env, url);

	jobject intent = NULL;

	/* Preferred: Intent(String action, String uriString) parses the URI
	 * itself, so no Uri class is needed. */
	jmethodID initTwo = find_method(env, intentClass, "<init>",
		"(Ljava/lang/String;Ljava/lang/String;)V");

	if (initTwo != NULL && action != NULL && u != NULL) {
		intent = (*env)->NewObject(env, intentClass, initTwo, action, u);
		(*env)->ExceptionClear(env);
	}

	if (intent == NULL) {
		/* Fallback: Intent(String action) + Uri.parse(url) + setData(uri). */
		jmethodID initOne = find_method(env, intentClass, "<init>",
			"(Ljava/lang/String;)V");

		if (initOne != NULL && action != NULL) {
			intent = (*env)->NewObject(env, intentClass, initOne, action);
			(*env)->ExceptionClear(env);
		}

		if (intent != NULL && u != NULL) {
			jclass uriClass = find_class(env, "android/net/Uri");

			if (uriClass != NULL) {
				jmethodID uriParse = (*env)->GetStaticMethodID(env, uriClass, "parse",
					"(Ljava/lang/String;)Landroid/net/Uri;");

				if (uriParse == NULL) {
					(*env)->ExceptionClear(env);
				}

				if (uriParse != NULL) {
					jobject uri = (*env)->CallStaticObjectMethod(env, uriClass,
						uriParse, u);

					(*env)->ExceptionClear(env);

					if (uri != NULL) {
						jmethodID setData = find_method(env, intentClass, "setData",
							"(Landroid/net/Uri;)Landroid/content/Intent;");

						if (setData != NULL) {
							jobject t = (*env)->CallObjectMethod(env, intent,
								setData, uri);

							(*env)->ExceptionClear(env);

							if (t != NULL) {
								intent = t;
							}
						}

						(*env)->DeleteLocalRef(env, uri);
					}
				}

				(*env)->DeleteLocalRef(env, uriClass);
			}
		}
	}

	if (intent == NULL || u == NULL) {
		LOGW("url: could not build the ACTION_VIEW intent (partial method tables)");
		snprintf(err, errlen, "Android runtime methods not found (Intent/Uri)");
		if (action != NULL) {
			(*env)->DeleteLocalRef(env, action);
		}
		if (u != NULL) {
			(*env)->DeleteLocalRef(env, u);
		}
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	/* NEW_TASK: starting from the (non-Activity) application context. */
	(*env)->CallObjectMethod(env, intent, addFlags, VIEW_FLAG_NEW_TASK);
	(*env)->ExceptionClear(env);

	(*env)->CallVoidMethod(env, ctx, startActivity, intent);

	if ((*env)->ExceptionOccurred(env) != NULL) {
		cam_exception(env, err, errlen, "open the browser");
	} else {
		LOGI("browser opened for %s", url);
	}

	if (intent != NULL) {
		(*env)->DeleteLocalRef(env, intent);
	}
	if (action != NULL) {
		(*env)->DeleteLocalRef(env, action);
	}
	(*env)->DeleteLocalRef(env, u);
	(*env)->DeleteLocalRef(env, ctxClass);
	(*env)->DeleteLocalRef(env, intentClass);
	(*env)->DeleteLocalRef(env, ctx);

	if (err[0] != '\0') {
		return -2;
	}

	return 0;
}

/* ka_open_url opens url in the default web browser. It returns 0 on
 * success, -1 when the Android runtime (JavaVM) could not be located (the
 * caller may fall back to a shell-based launch), or -2 with a message in
 * errbuf on any other failure. */
int ka_open_url(const char *url, char *errbuf, size_t errbuf_len) {
	char err[512];

	err[0] = '\0';

	JavaVM *vm = NULL;

	int attached = 0;

	JNIEnv *env = ka_env(&vm, &attached);

	if (env == NULL) {
		return -1;
	}

	int rc = open_url_impl(env, url, err, sizeof err);

	ka_done(vm, env, attached);

	if (rc != 0 && errbuf != NULL && errbuf_len > 0) {
		snprintf(errbuf, errbuf_len, "%s", err);
	}

	return rc;
}

/* --- foreground service ------------------------------------------------
 *
 * ka_foreground_start / ka_foreground_stop launch the io.umbralink
 * FgsBridgeActivity (compiled and injected as classes2.dex by
 * build-android.sh) with an implicit action intent. The trampoline then
 * starts or stops UmbralinkForegroundService with an explicit component
 * intent.
 *
 * Why the trampoline: this side runs on a manually-attached JNI goroutine
 * whose android.* method tables are partial, and Context.startForegroundService
 * / Context.startService do NOT resolve there (the lookup misses), so the
 * service cannot be started directly. The verified-working lookups (the same
 * set cam_capture_impl uses) are Intent.<init>(String), Intent.putExtra
 * (String,String), Intent.addFlags(int) and Context.startActivity(Intent) --
 * so we launch the activity with those, and let the activity, running on the
 * app's main thread with the full android.* method table, do the real
 * startForegroundService / stopService (see cam_capture_impl and AGENTS.md
 * "Android device gotchas").
 */
#define FGS_FLAG_NEW_TASK 0x10000000 /* Intent.FLAG_ACTIVITY_NEW_TASK */

/* The extra keys/values, and the private action, must match
 * FgsBridgeActivity.java. */
#define FGS_ACTION "io.umbralink.action.FGS"
#define FGS_EXTRA_CMD "io.umbralink.extra.CMD"
#define FGS_EXTRA_STATUS "io.umbralink.extra.STATUS"
#define FGS_CMD_START "start"
#define FGS_CMD_STOP "stop"

static int fg_service_launch(JNIEnv *env, const char *cmd, const char *status,
	char *err, size_t errlen) {

	jobject ctx = app_context(env);

	if (ctx == NULL) {
		snprintf(err, errlen, "could not obtain the application context");
		return -2;
	}

	jclass ctxClass = find_class(env, "android/content/Context");
	jclass intentClass = find_class(env, "android/content/Intent");

	if (ctxClass == NULL || intentClass == NULL) {
		snprintf(err, errlen, "Android runtime classes not found (Context, Intent)");
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	/* The verified-working lookups only (see cam_capture_impl). */
	jmethodID intentInit = find_method(env, intentClass, "<init>", "(Ljava/lang/String;)V");

	jmethodID putExtraSS = find_method(env, intentClass, "putExtra",
		"(Ljava/lang/String;Ljava/lang/String;)Landroid/content/Intent;");

	jmethodID addFlags = find_method(env, intentClass, "addFlags",
		"(I)Landroid/content/Intent;");

	jmethodID startActivity = find_method(env, ctxClass, "startActivity",
		"(Landroid/content/Intent;)V");

	if (intentInit == NULL || putExtraSS == NULL || addFlags == NULL ||
		startActivity == NULL) {
		LOGW("fgs: missing method ids (Intent.<init>, putExtra, addFlags, "
		     "Context.startActivity)");

		snprintf(err, errlen, "Android runtime methods not found (Intent/Context)");
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	jstring a = (*env)->NewStringUTF(env, FGS_ACTION);

	jobject intent = NULL;

	if (a != NULL && intentInit != NULL) {
		intent = (*env)->NewObject(env, intentClass, intentInit, a);
		(*env)->ExceptionClear(env);
	}

	if (a != NULL) {
		(*env)->DeleteLocalRef(env, a);
	}

	if (intent == NULL) {
		snprintf(err, errlen, "could not create the foreground service intent");
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	/* The command (start/stop). */
	jstring cmdKey = (*env)->NewStringUTF(env, FGS_EXTRA_CMD);
	jstring cmdVal = (*env)->NewStringUTF(env, cmd);

	(*env)->CallObjectMethod(env, intent, putExtraSS, cmdKey, cmdVal);
	(*env)->ExceptionClear(env);

	/* The status text (start only). */
	if (status != NULL && status[0] != '\0') {
		jstring stKey = (*env)->NewStringUTF(env, FGS_EXTRA_STATUS);
		jstring stVal = (*env)->NewStringUTF(env, status);

		(*env)->CallObjectMethod(env, intent, putExtraSS, stKey, stVal);
		(*env)->ExceptionClear(env);

		(*env)->DeleteLocalRef(env, stKey);
		(*env)->DeleteLocalRef(env, stVal);
	}

	(*env)->DeleteLocalRef(env, cmdKey);
	(*env)->DeleteLocalRef(env, cmdVal);

	/* NEW_TASK: starting from the (non-Activity) application context. */
	(*env)->CallObjectMethod(env, intent, addFlags, FGS_FLAG_NEW_TASK);
	(*env)->ExceptionClear(env);

	(*env)->CallVoidMethod(env, ctx, startActivity, intent);

	if ((*env)->ExceptionOccurred(env) != NULL) {
		cam_exception(env, err, errlen, "launch the foreground service trampoline");
	} else {
		LOGI("foreground service trampoline launched (%s)", cmd);
	}

	(*env)->DeleteLocalRef(env, intent);
	(*env)->DeleteLocalRef(env, ctxClass);
	(*env)->DeleteLocalRef(env, intentClass);
	(*env)->DeleteLocalRef(env, ctx);

	if (err[0] != '\0') {
		return -2;
	}

	return 0;
}

void ka_foreground_start(const char *status) {
	char err[256];

	err[0] = '\0';

	JavaVM *vm = NULL;

	int attached = 0;

	JNIEnv *env = ka_env(&vm, &attached);

	if (env == NULL) {
		return;
	}

	if (fg_service_launch(env, FGS_CMD_START, status, err, sizeof err) != 0) {
		LOGW("fgs: start failed: %s", err);
	}

	ka_done(vm, env, attached);
}

void ka_foreground_stop(void) {
	char err[256];

	err[0] = '\0';

	JavaVM *vm = NULL;

	int attached = 0;

	JNIEnv *env = ka_env(&vm, &attached);

	if (env == NULL) {
		return;
	}

	if (fg_service_launch(env, FGS_CMD_STOP, NULL, err, sizeof err) != 0) {
		LOGW("fgs: stop failed: %s", err);
	}

	ka_done(vm, env, attached);
}

/* --- notifications -----------------------------------------------------
 *
 * Notifications are posted by NotificationReceiver.java /
 * NotificationActivity.java (compiled into classes2.dex), which run on the
 * app's main thread with the full android.* method table. This side only
 * builds an action intent and broadcasts it with Context.sendBroadcast if
 * that lookup resolves on the attached JNI thread; otherwise it falls back to
 * launching NotificationActivity with the verified Context.startActivity
 * path (the same path the FGS trampoline uses).
 */
#define NOTIFY_ACTION "io.umbralink.action.NOTIFY"
#define NOTIFY_FLAG_FOREGROUND_NEW_TASK 0x10000000 /* FLAG_RECEIVER_FOREGROUND / FLAG_ACTIVITY_NEW_TASK */

/* new_string_utf8 converts standard UTF-8 (including 4-byte supplementary
 * characters) to a Java String. NewStringUTF expects modified UTF-8, which
 * rejects/emits wrong data for emoji and other non-BMP characters. */
static jstring new_string_utf8(JNIEnv *env, const char *s) {
	if (s == NULL) {
		s = "";
	}

	size_t n = strlen(s);
	jchar *buf = (jchar *)malloc((n + 1) * sizeof(jchar));

	if (buf == NULL) {
		return NULL;
	}

	size_t out = 0;
	size_t i = 0;

	while (i < n) {
		unsigned char c = (unsigned char)s[i];
		unsigned int cp = 0xFFFD;
		size_t extra = 0;

		if (c < 0x80) {
			cp = c;
		} else if ((c & 0xE0) == 0xC0 && i + 1 < n) {
			cp = ((unsigned int)(c & 0x1F) << 6) |
				((unsigned int)((unsigned char)s[i + 1] & 0x3F));
			extra = 1;
		} else if ((c & 0xF0) == 0xE0 && i + 2 < n) {
			cp = ((unsigned int)(c & 0x0F) << 12) |
				((unsigned int)((unsigned char)s[i + 1] & 0x3F) << 6) |
				((unsigned int)((unsigned char)s[i + 2] & 0x3F));
			extra = 2;
		} else if ((c & 0xF8) == 0xF0 && i + 3 < n) {
			cp = ((unsigned int)(c & 0x07) << 18) |
				((unsigned int)((unsigned char)s[i + 1] & 0x3F) << 12) |
				((unsigned int)((unsigned char)s[i + 2] & 0x3F) << 6) |
				((unsigned int)((unsigned char)s[i + 3] & 0x3F));
			extra = 3;
		}

		if (cp > 0x10FFFF) {
			cp = 0xFFFD;
		}

		if (cp <= 0xFFFF) {
			buf[out++] = (jchar)cp;
		} else {
			cp -= 0x10000;
			buf[out++] = (jchar)(0xD800 + (cp >> 10));
			buf[out++] = (jchar)(0xDC00 + (cp & 0x3FF));
		}

		i += extra + 1;
	}

	jstring result = (*env)->NewString(env, buf, (jsize)out);

	free(buf);

	return result;
}

static int notify_put_extra(JNIEnv *env, jobject intent, jmethodID putExtraSS,
		const char *key, const char *value) {
	jstring k = (*env)->NewStringUTF(env, key);
	jstring v = new_string_utf8(env, value == NULL ? "" : value);

	if (k == NULL || v == NULL) {
		if (k != NULL) (*env)->DeleteLocalRef(env, k);
		if (v != NULL) (*env)->DeleteLocalRef(env, v);
		return -1;
	}

	(*env)->CallObjectMethod(env, intent, putExtraSS, k, v);

	int failed = (*env)->ExceptionCheck(env) ? 1 : 0;

	if (failed) {
		(*env)->ExceptionClear(env);
	}

	(*env)->DeleteLocalRef(env, k);
	(*env)->DeleteLocalRef(env, v);

	return failed ? -1 : 0;
}

static int notify_impl(JNIEnv *env, const char *title, const char *message,
		const char *icon, const char *small_icon, const char *sound,
		const char *marker, const char *url, int notif_id, char *err,
		size_t errlen) {
	jobject ctx = app_context(env);

	if (ctx == NULL) {
		snprintf(err, errlen, "could not obtain the application context");
		return -2;
	}

	jclass ctxClass = find_class(env, "android/content/Context");
	jclass intentClass = find_class(env, "android/content/Intent");

	if (ctxClass == NULL || intentClass == NULL) {
		snprintf(err, errlen, "Android runtime classes not found (Context, Intent)");
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	jmethodID intentInit = find_method(env, intentClass, "<init>", "(Ljava/lang/String;)V");
	jmethodID putExtraSS = find_method(env, intentClass, "putExtra",
		"(Ljava/lang/String;Ljava/lang/String;)Landroid/content/Intent;");
	jmethodID addFlags = find_method(env, intentClass, "addFlags", "(I)Landroid/content/Intent;");
	jmethodID sendBroadcast = find_method(env, ctxClass, "sendBroadcast",
		"(Landroid/content/Intent;)V");
	jmethodID setPackage = find_method(env, intentClass, "setPackage",
		"(Ljava/lang/String;)Landroid/content/Intent;");
	jmethodID startActivity = find_method(env, ctxClass, "startActivity",
		"(Landroid/content/Intent;)V");

	/* Use the broadcast path only when we can target our own package
	 * explicitly (package-targeted broadcasts are exempt from Android 8+
	 * manifest-receiver implicit-broadcast restrictions). Otherwise use
	 * the activity trampoline with the verified startActivity lookup. */
	int use_broadcast = (sendBroadcast != NULL && setPackage != NULL);

	if (intentInit == NULL || putExtraSS == NULL || addFlags == NULL ||
		(!use_broadcast && startActivity == NULL)) {
		snprintf(err, errlen, "Android runtime methods not found (Intent/Context notification dispatch)");
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	jstring action = (*env)->NewStringUTF(env, NOTIFY_ACTION);
	jobject intent = NULL;

	if (action != NULL) {
		intent = (*env)->NewObject(env, intentClass, intentInit, action);
		(*env)->ExceptionClear(env);
		(*env)->DeleteLocalRef(env, action);
	}

	if (intent == NULL) {
		snprintf(err, errlen, "could not create the notification intent");
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	char idbuf[32];
	snprintf(idbuf, sizeof idbuf, "%d", notif_id);

	int put_failed =
		notify_put_extra(env, intent, putExtraSS, "title", title) ||
		notify_put_extra(env, intent, putExtraSS, "message", message) ||
		notify_put_extra(env, intent, putExtraSS, "icon", icon) ||
		notify_put_extra(env, intent, putExtraSS, "small_icon", small_icon) ||
		notify_put_extra(env, intent, putExtraSS, "sound", sound) ||
		notify_put_extra(env, intent, putExtraSS, "marker", marker) ||
		notify_put_extra(env, intent, putExtraSS, "url", url) ||
		notify_put_extra(env, intent, putExtraSS, "id", idbuf);

	if (put_failed) {
		snprintf(err, errlen, "could not attach notification extras");
		(*env)->DeleteLocalRef(env, intent);
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	if (use_broadcast) {
		jstring pkg = (*env)->NewStringUTF(env, "io.umbralink");
		if (pkg != NULL) {
			(*env)->CallObjectMethod(env, intent, setPackage, pkg);
			(*env)->ExceptionClear(env);
			(*env)->DeleteLocalRef(env, pkg);
		} else {
			use_broadcast = 0;
		}
	}

	(*env)->CallObjectMethod(env, intent, addFlags, NOTIFY_FLAG_FOREGROUND_NEW_TASK);
	(*env)->ExceptionClear(env);

	if (use_broadcast) {
		(*env)->CallVoidMethod(env, ctx, sendBroadcast, intent);
	} else {
		LOGW("notify: package-targeted broadcast unavailable; using activity trampoline");
		(*env)->CallVoidMethod(env, ctx, startActivity, intent);
	}

	if ((*env)->ExceptionOccurred(env) != NULL) {
		cam_exception(env, err, errlen, "dispatch notification");
	} else {
		LOGI("notification intent dispatched (id=%d)", notif_id);
	}

	(*env)->DeleteLocalRef(env, intent);
	(*env)->DeleteLocalRef(env, ctxClass);
	(*env)->DeleteLocalRef(env, intentClass);
	(*env)->DeleteLocalRef(env, ctx);

	return err[0] != '\0' ? -2 : 0;
}

int ka_notify(const char *title, const char *message, const char *icon,
		const char *small_icon, const char *sound, const char *marker,
		const char *url, int notif_id, char *errbuf, size_t errbuf_len) {
	char err[512];

	err[0] = '\0';

	JavaVM *vm = NULL;
	int attached = 0;
	JNIEnv *env = ka_env(&vm, &attached);

	if (env == NULL) {
		return -1;
	}

	int rc = notify_impl(env, title, message, icon, small_icon, sound, marker,
		url, notif_id, err, sizeof err);

	ka_done(vm, env, attached);

	if (rc != 0 && errbuf != NULL && errbuf_len > 0) {
		snprintf(errbuf, errbuf_len, "%s", err);
	}

	return rc;
}

/* ka_runtime_available reports whether a JNIEnv can be obtained for the
 * current thread (0/1). It is a cheap probe: the JavaVM lookup is cached. */
int ka_runtime_available(void) {
	JavaVM *vm = NULL;

	int attached = 0;

	JNIEnv *env = ka_env(&vm, &attached);

	int ok = (env != NULL);

	ka_done(vm, env, attached);

	return ok;
}

/* --- entry points ------------------------------------------------------ */

static char *ka_strdup(const char *s) {
	size_t n = strlen(s) + 1;
	char *p = malloc(n);

	if (p != NULL) {
		memcpy(p, s, n);
	}

	return p;
}

/* ka_app_data_dir returns the app's private files directory
 * (e.g. /data/data/<pkg>/files) as a malloc'd string, or NULL on failure.
 * The caller frees it with free(). */
char *ka_app_data_dir(void) {
	JavaVM *vm = NULL;

	int attached = 0;

	char *result = NULL;

	JNIEnv *env = ka_env(&vm, &attached);

	if (env == NULL) {
		return NULL;
	}

	jobject ctx = app_context(env);

	if (ctx != NULL) {
		jclass ctxClass = find_class(env, "android/content/Context");

		if (ctxClass != NULL) {
			jmethodID getDir = find_method(env, ctxClass, "getFilesDir",
				"()Ljava/io/File;");

			if (getDir != NULL) {
				jobject f = (*env)->CallObjectMethod(env, ctx, getDir);

				(*env)->ExceptionClear(env);

				if (f != NULL) {
					jclass fClass = (*env)->GetObjectClass(env, f);

					if (fClass != NULL) {
						jmethodID getAbs = find_method(env, fClass,
							"getAbsolutePath", "()Ljava/lang/String;");

						if (getAbs != NULL) {
							jstring s = (jstring)(*env)->CallObjectMethod(env, f, getAbs);

							(*env)->ExceptionClear(env);

							if (s != NULL) {
								const char *cs = (*env)->GetStringUTFChars(env, s, NULL);

								if (cs != NULL) {
									result = ka_strdup(cs);
									(*env)->ReleaseStringUTFChars(env, s, cs);
								}

								(*env)->DeleteLocalRef(env, s);
							}
						}

						(*env)->DeleteLocalRef(env, fClass);
					}

					(*env)->DeleteLocalRef(env, f);
				}
			}

			(*env)->DeleteLocalRef(env, ctxClass);
		}

		(*env)->DeleteLocalRef(env, ctx);
	}

	ka_done(vm, env, attached);

	return result;
}

void ka_activate(void) {
	JavaVM *vm = NULL;

	int attached = 0;

	JNIEnv *env = ka_env(&vm, &attached);

	if (env == NULL) {
		return;
	}

	jobject ctx = app_context(env);

	if (ctx == NULL) {
		LOGW("could not obtain the application context");
	} else {
		if (g_wakelock == NULL) {
			jobject wl = acquire_wakelock(env, ctx);

			if (wl != NULL) {
				g_wakelock = wl;
			}
		}

		request_battery_exemption(env, ctx);

		(*env)->DeleteLocalRef(env, ctx);
	}

	ka_done(vm, env, attached);
}

void ka_deactivate(void) {
	JavaVM *vm = NULL;

	int attached = 0;

	JNIEnv *env = ka_env(&vm, &attached);

	if (env == NULL) {
		return;
	}

	release_wakelock(env);

	ka_done(vm, env, attached);
}

/* --- service shortcuts -------------------------------------------------
 *
 * The native shortcut bridge (ShortcutBridgeActivity, classes2.dex) asks
 * ShortcutManager to pin/remove a launcher icon. It is started through the
 * same verified action-intent path as the FGS trampoline because the
 * attached JNI goroutine cannot call ShortcutManager directly.
 */
#define SHORTCUT_ACTION "io.umbralink.action.SHORTCUT"
#define SHORTCUT_EXTRA_CMD "io.umbralink.extra.SHORTCUT_CMD"
#define SHORTCUT_EXTRA_ID "io.umbralink.extra.SHORTCUT_ID"
#define SHORTCUT_EXTRA_LABEL "io.umbralink.extra.SHORTCUT_LABEL"
#define SHORTCUT_EXTRA_ICON "io.umbralink.extra.SHORTCUT_ICON"
#define SHORTCUT_EXTRA_PROFILE "io.umbralink.extra.PROFILE"

static int shortcut_command_launch(JNIEnv *env, const char *cmd, const char *id,
	const char *label, const char *icon, const char *profile,
	char *err, size_t errlen) {

	jobject ctx = app_context(env);
	if (ctx == NULL) {
		snprintf(err, errlen, "could not obtain the application context");
		return -2;
	}

	jclass ctxClass = find_class(env, "android/content/Context");
	jclass intentClass = find_class(env, "android/content/Intent");
	if (ctxClass == NULL || intentClass == NULL) {
		snprintf(err, errlen, "Android runtime classes not found (Context, Intent)");
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	jmethodID intentInit = find_method(env, intentClass, "<init>", "(Ljava/lang/String;)V");
	jmethodID putExtraSS = find_method(env, intentClass, "putExtra",
		"(Ljava/lang/String;Ljava/lang/String;)Landroid/content/Intent;");
	jmethodID addFlags = find_method(env, intentClass, "addFlags", "(I)Landroid/content/Intent;");
	jmethodID startActivity = find_method(env, ctxClass, "startActivity", "(Landroid/content/Intent;)V");

	if (intentInit == NULL || putExtraSS == NULL || addFlags == NULL || startActivity == NULL) {
		snprintf(err, errlen, "Android runtime methods not found (Intent/Context)");
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	jstring action = (*env)->NewStringUTF(env, SHORTCUT_ACTION);
	jobject intent = (*env)->NewObject(env, intentClass, intentInit, action);
	if (action != NULL) {
		(*env)->DeleteLocalRef(env, action);
	}
	if (intent == NULL) {
		snprintf(err, errlen, "could not create the shortcut intent");
		(*env)->DeleteLocalRef(env, ctxClass);
		(*env)->DeleteLocalRef(env, intentClass);
		(*env)->DeleteLocalRef(env, ctx);
		return -2;
	}

	const char *keys[] = {SHORTCUT_EXTRA_CMD, SHORTCUT_EXTRA_ID, SHORTCUT_EXTRA_LABEL, SHORTCUT_EXTRA_ICON, SHORTCUT_EXTRA_PROFILE};
	const char *vals[] = {cmd, id, label, icon, profile};
	for (int i = 0; i < 5; i++) {
		if (vals[i] == NULL || vals[i][0] == '\0') {
			continue;
		}
		jstring k = (*env)->NewStringUTF(env, keys[i]);
		jstring v = new_string_utf8(env, vals[i]);
		if (k != NULL && v != NULL) {
			(*env)->CallObjectMethod(env, intent, putExtraSS, k, v);
			(*env)->ExceptionClear(env);
		}
		if (k != NULL) (*env)->DeleteLocalRef(env, k);
		if (v != NULL) (*env)->DeleteLocalRef(env, v);
	}

	(*env)->CallObjectMethod(env, intent, addFlags, FGS_FLAG_NEW_TASK);
	(*env)->ExceptionClear(env);
	(*env)->CallVoidMethod(env, ctx, startActivity, intent);
	if ((*env)->ExceptionOccurred(env) != NULL) {
		cam_exception(env, err, errlen, "launch the shortcut bridge");
	}

	(*env)->DeleteLocalRef(env, intent);
	(*env)->DeleteLocalRef(env, ctxClass);
	(*env)->DeleteLocalRef(env, intentClass);
	(*env)->DeleteLocalRef(env, ctx);

	return err[0] == '\0' ? 0 : -2;
}

int ka_shortcut_command(const char *cmd, const char *id, const char *label,
	const char *icon, const char *profile, char *errbuf, size_t errbuf_len) {
	char err[256];
	err[0] = '\0';

	JavaVM *vm = NULL;
	int attached = 0;
	JNIEnv *env = ka_env(&vm, &attached);
	if (env == NULL) {
		if (errbuf != NULL && errbuf_len > 0) {
			snprintf(errbuf, errbuf_len, "Android runtime (JavaVM) not available");
		}
		return -1;
	}

	int rc = shortcut_command_launch(env, cmd, id, label, icon, profile, err, sizeof err);
	ka_done(vm, env, attached);

	if (rc != 0 && errbuf != NULL && errbuf_len > 0) {
		snprintf(errbuf, errbuf_len, "%s", err);
	}
	return rc;
}
