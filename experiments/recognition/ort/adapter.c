// Offline experiment only. Keep MaaDeps in charge of every public ORT object.
// The private Core ML session sees only borrowed CPU buffers, never a foreign
// OrtValue, allocator, status or environment. One bridge per replay process.
#include "onnxruntime_c_api.h"
#include <dlfcn.h>
#include <math.h>
#include <pthread.h>
#include <stdio.h>
#include <unistd.h>

enum { SKILL, DIRECTION, BARS, DET, REC, COUNT };
struct Spec {
    const char *name, *digest, *input, *output, *adapted_output;
    int64_t h, w, dims[4];
    size_t rank;
};
static const struct Spec specs[COUNT] = {
#include "specs.inc"
};
static const OrtApi *stock, *ml;
static OrtApi api;
static OrtApiBase base;
static OrtEnv *env;
static OrtMemoryInfo *memory;
static OrtSession *models[COUNT];
static bool failed[COUNT];
static const char *home;
static pthread_mutex_t lock = PTHREAD_MUTEX_INITIALIZER;
static struct Entry { OrtSession *session; int kind; } entries[32];
static uint64_t counts[COUNT][4]; // accepted calls, unsupported/fallback, failed, reviewed

static const OrtApiBase *open_runtime(const char *path)
{
    void *lib = dlopen(path, RTLD_LOCAL | RTLD_NOW | RTLD_FIRST);
    const OrtApiBase *(*get)(void) = lib ? dlsym(lib, "OrtGetApiBase") : NULL;
    if (!get) {
        fprintf(stderr, "ORT load error: %s\n", dlerror());
        return NULL;
    }
    const OrtApiBase *b = get();
    return strcmp(b->GetVersionString(), "1.29.0") == 0 ? b : NULL;
}

static bool ok(const OrtApi *owner, OrtStatus *s)
{
    if (!s) return true;
    fprintf(stderr, "ORT replay: %s\n", owner->GetErrorMessage(s));
    owner->ReleaseStatus(s);
    return false;
}

static int identify(const void *bytes, size_t len)
{
    if (!bytes || !len || len > (128u << 20)) return -1;
    unsigned char digest[32];
    unsigned char *(*sha)(const void *, uint32_t, unsigned char *) = dlsym(RTLD_DEFAULT, "CC_SHA256");
    if (!sha || !sha(bytes, (uint32_t)len, digest)) return -1;
    char hex[65];
    for (size_t i = 0; i < sizeof digest; ++i) snprintf(hex + 2*i, 3, "%02x", digest[i]);
    for (int i = 0; i < COUNT; ++i) if (!strcmp(hex, specs[i].digest)) return i;
    return -1;
}

static void remember(OrtSession *session, int kind)
{
    if (kind < 0) return;
    pthread_mutex_lock(&lock);
    for (size_t i = 0; i < 32; ++i) {
        if (!entries[i].session) {
            entries[i] = (struct Entry){session, kind};
            break;
        }
    }
    pthread_mutex_unlock(&lock);
}

static OrtStatus *from_file(const OrtEnv *e, const char *path, const OrtSessionOptions *opt, OrtSession **out)
{
    OrtStatus *s = stock->CreateSession(e, path, opt, out);
    if (s) return s;
    FILE *f = fopen(path, "rb");
    if (f) {
        if (!fseek(f, 0, SEEK_END)) {
            long size = ftell(f);
            if (size > 0 && size <= (128 << 20)) {
                rewind(f);
                void *p = malloc(size);
                if (p && fread(p, 1, size, f) == (size_t)size) remember(*out, identify(p, size));
                free(p);
            }
        }
        fclose(f);
    }
    return NULL;
}

static OrtStatus *from_array(const OrtEnv *e, const void *p, size_t n, const OrtSessionOptions *opt, OrtSession **out)
{
    OrtStatus *s = stock->CreateSessionFromArray(e, p, n, opt, out);
    if (!s) remember(*out, identify(p, n));
    return s;
}

static void release(OrtSession *s)
{
    pthread_mutex_lock(&lock);
    for (size_t i = 0; i < 32; ++i) if (entries[i].session == s) entries[i].session = NULL;
    pthread_mutex_unlock(&lock);
    stock->ReleaseSession(s);
}

static bool prepare(int k)
{
    if (models[k]) return true;
    if (!ml) {
        const OrtApiBase *b = open_runtime("@loader_path/coreml-ort.dylib");
        if (!b || !(ml = b->GetApi(ORT_API_VERSION))) return false;
    }
    if (!env && !ok(ml, ml->CreateEnv(ORT_LOGGING_LEVEL_ERROR, "replay", &env))) return false;
    if (!memory && !ok(ml, ml->CreateCpuMemoryInfo(OrtArenaAllocator, OrtMemTypeDefault, &memory))) return false;
    char path[2048], cache[2048];
    snprintf(path, sizeof path, "%s/models/%s.onnx", home, specs[k].name);
    snprintf(cache, sizeof cache, "%s/cache/%s", home, specs[k].name);
    const char *keys[] = {"ModelFormat", "MLComputeUnits", "RequireStaticInputShapes", "ModelCacheDirectory"};
    const char *vals[] = { k < BARS ? "NeuralNetwork" : "MLProgram",
                           k < DET ? "CPUAndNeuralEngine" : "CPUAndGPU", "1", cache };
    OrtSessionOptions *opts = NULL;
    if (!ok(ml, ml->CreateSessionOptions(&opts))) return false;
    bool ready = ok(ml, ml->SetIntraOpNumThreads(opts, 2)) &&
                 ok(ml, ml->SetSessionGraphOptimizationLevel(opts, ORT_ENABLE_BASIC)) &&
                 ok(ml, ml->AddSessionConfigEntry(opts, "session.disable_cpu_ep_fallback", "1")) &&
                 ok(ml, ml->SessionOptionsAppendExecutionProvider(opts, "CoreML", keys, vals, 4)) &&
                 ok(ml, ml->CreateSession(env, path, opts, &models[k]));
    ml->ReleaseSessionOptions(opts);
    return ready;
}

static float *cpu_tensor(OrtValue *value, int64_t *dims, size_t rank)
{
    const OrtMemoryInfo *info;
    OrtMemoryInfoDeviceType device;
    if (!ok(stock, stock->GetTensorMemoryInfo(value, &info))) return NULL;
    stock->MemoryInfoGetDeviceType(info, &device);
    if (device != OrtMemoryInfoDeviceType_CPU) return NULL;
    OrtTensorTypeAndShapeInfo *shape = NULL;
    if (!ok(stock, stock->GetTensorTypeAndShape(value, &shape))) return NULL;
    ONNXTensorElementDataType type;
    size_t n;
    bool valid = ok(stock, stock->GetTensorElementType(shape, &type)) &&
                 type == ONNX_TENSOR_ELEMENT_DATA_TYPE_FLOAT &&
                 ok(stock, stock->GetDimensionsCount(shape, &n)) && n == rank &&
                 ok(stock, stock->GetDimensions(shape, dims, rank));
    stock->ReleaseTensorTypeAndShapeInfo(shape);
    void *p = NULL;
    return valid && ok(stock, stock->GetTensorMutableData(value, &p)) ? p : NULL;
}

static bool predict(int k, float *src, float *dst, size_t length)
{
    const struct Spec *spec = &specs[k];
    const int64_t dims[] = {1, 3, spec->h, spec->w};
    OrtValue *x = NULL, *y = NULL;
    bool success = ok(ml, ml->CreateTensorWithDataAsOrtValue(memory, src, 3*spec->h*spec->w*sizeof(float),
                        dims, 4, ONNX_TENSOR_ELEMENT_DATA_TYPE_FLOAT, &x)) &&
                   ok(ml, ml->CreateTensorWithDataAsOrtValue(memory, dst, length*sizeof(float),
                        spec->dims, spec->rank, ONNX_TENSOR_ELEMENT_DATA_TYPE_FLOAT, &y)) &&
                   ok(ml, ml->Run(models[k], NULL, &spec->input, (const OrtValue *const *)&x, 1,
                                  &spec->adapted_output, 1, &y));
    if (x) ml->ReleaseValue(x);
    if (y) ml->ReleaseValue(y);
    if (!success) return false;
    for (size_t i = 0; i < length; i++) if (!isfinite(dst[i])) return false;
    if (k == DIRECTION) {
        float peak = dst[0], sum = 0;
        for (int i = 1; i < 4; ++i) peak = fmaxf(peak, dst[i]);
        for (int i = 0; i < 4; ++i) sum += expf(dst[i] - peak);
        for (int i = 0; i < 4; ++i) dst[i] -= peak + logf(sum);
    }
    return true;
}

static bool review(int k, const float *data)
{
    if (k == BARS) {
        for (int i = 4*8400; i < 5*8400; ++i)
            if (fabsf(data[i] - .30f) <= .02f) return true;
    }
    if (k == SKILL) {
        float top = fmaxf(data[0], fmaxf(data[1], data[2]));
        float low = fminf(data[0], fminf(data[1], data[2]));
        float second = data[0] + data[1] + data[2] - top - low;
        float r = expf(second - top);
        return (1-r) / (1+r+expf(low-top)) < .05f;
    }
    return false;
}

static bool accelerate(int k, const OrtValue *input, OrtValue **out)
{
    const struct Spec *spec = &specs[k];
    int64_t dims[4], expected[4], actual[4];
    float *src = cpu_tensor((OrtValue *)input, dims, 4);
    if (!src || dims[0] < 1 || dims[0] > (k == REC ? 6 : 1) ||
        dims[1] != 3 || dims[2] != spec->h || dims[3] != spec->w || failed[k]) return false;
    memcpy(expected, spec->dims, sizeof expected);
    expected[0] = dims[0];
    size_t length = 1;
    for (size_t i = 1; i < spec->rank; ++i) length *= expected[i];
    OrtValue *value = *out;
    if (!value) {
        OrtAllocator *alloc;
        if (!ok(stock, stock->GetAllocatorWithDefaultOptions(&alloc)) ||
            !ok(stock, stock->CreateTensorAsOrtValue(alloc, expected, spec->rank,
                                    ONNX_TENSOR_ELEMENT_DATA_TYPE_FLOAT, &value))) return false;
    }
    float *dst = cpu_tensor(value, actual, spec->rank);
    if (!dst || memcmp(expected, actual, spec->rank*sizeof(int64_t))) goto fallback;
    if (!prepare(k)) goto error;
    for (int i = 0; i < dims[0]; ++i)
        if (!predict(k, src+i*3*spec->h*spec->w, dst+i*length, length)) goto error;
    if (review(k, dst)) {
        counts[k][3]++;
        goto fallback;
    }
    *out = value;
    return true;
error:
    failed[k] = true;
    counts[k][2]++;
fallback:
    if (!*out) stock->ReleaseValue(value);
    return false;
}

static OrtStatus *run(OrtSession *s, const OrtRunOptions *opts, const char *const *ins,
                      const OrtValue *const *xs, size_t ni, const char *const *outs, size_t no, OrtValue **ys)
{
    bool done = false;
    pthread_mutex_lock(&lock);
    for (int i = 0; i < 32; ++i) {
        if (entries[i].session != s) continue;
        int k = entries[i].kind;
        done = ni == 1 && no == 1 && !strcmp(ins[0], specs[k].input) && !strcmp(outs[0], specs[k].output) &&
               accelerate(k, xs[0], ys);
        counts[k][done ? 0 : 1]++;
        break;
    }
    pthread_mutex_unlock(&lock);
    return done ? NULL : stock->Run(s, opts, ins, xs, ni, outs, no, ys);
}

// FastDeploy uses RunWithBinding. Keep the original binding intact for
// fallback. The separate output binding lets stock ORT own and return the
// result with its usual allocator, even for repeated GetBoundOutputValues.
struct Binding {
    OrtIoBinding *id, *result;
    OrtValue *input;
    int kind;
    bool cpu_output, active;
};
static struct Binding bindings[32];

static struct Binding *lookup(const OrtIoBinding *id)
{
    for (size_t i = 0; i < 32; ++i)
        if (bindings[i].id == id) return &bindings[i];
    return NULL;
}

static OrtStatus *create_binding(OrtSession *s, OrtIoBinding **out)
{
    OrtStatus *status = stock->CreateIoBinding(s, out);
    if (status) return status;
    pthread_mutex_lock(&lock);
    for (size_t i = 0; i < 32; ++i) {
        if (entries[i].session != s || entries[i].kind < DET) continue;
        struct Binding *b = lookup(NULL);
        if (b && ok(stock, stock->CreateIoBinding(s, &b->result))) {
            b->id = *out;
            b->kind = entries[i].kind;
        }
        break;
    }
    pthread_mutex_unlock(&lock);
    return NULL;
}

static void drop_input(struct Binding *b)
{
    if (b->input) stock->ReleaseValue(b->input);
    b->input = NULL;
    b->active = false;
}

static void free_binding(OrtIoBinding *id)
{
    pthread_mutex_lock(&lock);
    struct Binding *b = id ? lookup(id) : NULL;
    if (b) {
        drop_input(b);
        stock->ReleaseIoBinding(b->result);
        *b = (struct Binding){0};
    }
    pthread_mutex_unlock(&lock);
    stock->ReleaseIoBinding(id);
}

static void clear_inputs(OrtIoBinding *id)
{
    pthread_mutex_lock(&lock);
    struct Binding *b = lookup(id);
    if (b) drop_input(b);
    pthread_mutex_unlock(&lock);
    stock->ClearBoundInputs(id);
}

static void clear_outputs(OrtIoBinding *id)
{
    pthread_mutex_lock(&lock);
    struct Binding *b = lookup(id);
    if (b) {
        b->cpu_output = b->active = false;
        stock->ClearBoundOutputs(b->result);
    }
    pthread_mutex_unlock(&lock);
    stock->ClearBoundOutputs(id);
}

static OrtStatus *bind_input(OrtIoBinding *id, const char *name, const OrtValue *input)
{
    OrtStatus *s = stock->BindInput(id, name, input);
    if (s) return s;
    pthread_mutex_lock(&lock);
    struct Binding *b = lookup(id);
    if (b) {
        drop_input(b);
        const struct Spec *spec = &specs[b->kind];
        int64_t dims[4];
        float *src = cpu_tensor((OrtValue *)input, dims, 4);
        const OrtMemoryInfo *info;
        // The stock binding owns the tensor storage through RunWithBinding.
        // Borrow only its contiguous CPU bytes, not FastDeploy's OrtValue.
        if (src && !strcmp(name, spec->input) && dims[0] >= 1 && dims[0] <= (b->kind == REC ? 6 : 1) &&
            dims[1] == 3 && dims[2] == spec->h && dims[3] == spec->w &&
            ok(stock, stock->GetTensorMemoryInfo(input, &info))) {
            ok(stock, stock->CreateTensorWithDataAsOrtValue(info, src, dims[0]*3*dims[2]*dims[3]*sizeof(float),
                      dims, 4, ONNX_TENSOR_ELEMENT_DATA_TYPE_FLOAT, &b->input));
        }
    }
    pthread_mutex_unlock(&lock);
    return NULL;
}

static OrtStatus *bind_device(OrtIoBinding *id, const char *name, const OrtMemoryInfo *info)
{
    OrtStatus *s = stock->BindOutputToDevice(id, name, info);
    if (s) return s;
    pthread_mutex_lock(&lock);
    struct Binding *b = lookup(id);
    if (b) {
        OrtMemoryInfoDeviceType device;
        stock->MemoryInfoGetDeviceType(info, &device);
        b->cpu_output = device == OrtMemoryInfoDeviceType_CPU && !strcmp(name, specs[b->kind].output);
        b->active = false;
    }
    pthread_mutex_unlock(&lock);
    return NULL;
}

static OrtStatus *bind_output(OrtIoBinding *id, const char *name, const OrtValue *value)
{
    pthread_mutex_lock(&lock);
    struct Binding *b = lookup(id);
    if (b) b->cpu_output = b->active = false;
    pthread_mutex_unlock(&lock);
    return stock->BindOutput(id, name, value);
}

static OrtStatus *bound(OrtSession *s, const OrtRunOptions *opts, const OrtIoBinding *id)
{
    bool done = false;
    pthread_mutex_lock(&lock);
    struct Binding *b = lookup(id);
    if (b) {
        int k = b->kind;
        OrtValue *output = NULL;
        stock->ClearBoundOutputs(b->result);
        done = b->cpu_output && b->input && accelerate(k, b->input, &output) &&
               ok(stock, stock->BindOutput(b->result, specs[k].output, output));
        if (output) stock->ReleaseValue(output);
        b->active = done;
        counts[k][done ? 0 : 1]++;
    }
    pthread_mutex_unlock(&lock);
    return done ? NULL : stock->RunWithBinding(s, opts, id);
}

static OrtStatus *values(const OrtIoBinding *id, OrtAllocator *a, OrtValue ***out, size_t *n)
{
    pthread_mutex_lock(&lock);
    struct Binding *b = lookup(id);
    OrtStatus *s = stock->GetBoundOutputValues(b && b->active ? b->result : id, a, out, n);
    pthread_mutex_unlock(&lock);
    return s;
}

static const OrtApi *get_api(uint32_t version)
{
    return version == ORT_API_VERSION ? &api : NULL;
}

static void init(void)
{
    home = getenv("MAA_MAC_HOME");
    const char *test = getenv("MAA_MAC_TEST");
    char marker[2048];
    if (!home || strlen(home) > 1800 || !test || strcmp(test, "1")) abort();
    snprintf(marker, sizeof marker, "%s/.maamac-test", home);
    if (access(marker, F_OK)) abort();
    const OrtApiBase *b = open_runtime("@loader_path/stock-ort.dylib");
    if (!b || !(stock = b->GetApi(ORT_API_VERSION))) abort();
    base = *b;
    base.GetApi = get_api;
    api = *stock;
    api.CreateSession = from_file;
    api.CreateSessionFromArray = from_array;
    api.ReleaseSession = release;
    api.Run = run;
    api.CreateIoBinding = create_binding;
    api.ReleaseIoBinding = free_binding;
    api.ClearBoundInputs = clear_inputs;
    api.ClearBoundOutputs = clear_outputs;
    api.BindInput = bind_input;
    api.BindOutput = bind_output;
    api.BindOutputToDevice = bind_device;
    api.RunWithBinding = bound;
    api.GetBoundOutputValues = values;
}

const OrtApiBase *OrtGetApiBase(void)
{
    static pthread_once_t once = PTHREAD_ONCE_INIT;
    pthread_once(&once, init);
    return &base;
}

uint64_t ReplayCount(int k, int index)
{
    pthread_mutex_lock(&lock);
    uint64_t result = counts[k][index];
    pthread_mutex_unlock(&lock);
    return result;
}
