import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.Arrays;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.LongAdder;

/**
 * Load tester for snip redirects. Runs as a single file, no build step:
 *
 *   java bench/SnipBench.java http://127.0.0.1:8080/docs -c 64 -n 20000
 *
 * Every worker is a virtual thread, so thousands of concurrent requests are cheap.
 * Redirects are not followed: we measure snip itself, not the target site.
 */
public class SnipBench {

    record Options(URI url, int concurrency, int requests, Duration timeout) {

        static Options parse(String[] args) {
            URI url = null;
            int concurrency = 50;
            int requests = 5_000;
            int timeoutMs = 5_000;
            for (int i = 0; i < args.length; i++) {
                switch (args[i]) {
                    case "-c" -> concurrency = Integer.parseInt(args[++i]);
                    case "-n" -> requests = Integer.parseInt(args[++i]);
                    case "-t" -> timeoutMs = Integer.parseInt(args[++i]);
                    default -> {
                        if (args[i].startsWith("-")) throw new IllegalArgumentException("unknown option " + args[i]);
                        url = URI.create(args[i]);
                    }
                }
            }
            if (url == null || url.getScheme() == null) throw new IllegalArgumentException("missing URL");
            if (concurrency < 1 || requests < 1) throw new IllegalArgumentException("-c and -n must be positive");
            return new Options(url, Math.min(concurrency, requests), requests, Duration.ofMillis(timeoutMs));
        }
    }

    record Result(int requests, long elapsedNanos, long[] latenciesMicros, Map<String, Integer> statuses) {

        double perSecond() {
            return requests / (elapsedNanos / 1e9);
        }
    }

    /** Nearest-rank percentile on an already sorted array. */
    static long percentile(long[] sorted, double p) {
        if (sorted.length == 0) return 0;
        int rank = (int) Math.ceil(p / 100.0 * sorted.length);
        return sorted[Math.max(0, Math.min(sorted.length - 1, rank - 1))];
    }

    static Result run(Options o) throws InterruptedException {
        var client = HttpClient.newBuilder()
                .followRedirects(HttpClient.Redirect.NEVER)
                .version(HttpClient.Version.HTTP_1_1)
                .connectTimeout(o.timeout())
                .build();
        var request = HttpRequest.newBuilder(o.url())
                .timeout(o.timeout())
                .header("User-Agent", "snip-bench")
                .GET()
                .build();

        long[] latencies = new long[o.requests()];
        var next = new AtomicInteger();
        var statuses = new ConcurrentHashMap<String, LongAdder>();

        long start = System.nanoTime();
        try (var pool = Executors.newVirtualThreadPerTaskExecutor()) {
            for (int w = 0; w < o.concurrency(); w++) {
                pool.submit(() -> {
                    int i;
                    while ((i = next.getAndIncrement()) < o.requests()) {
                        long t0 = System.nanoTime();
                        String key;
                        try {
                            var resp = client.send(request, HttpResponse.BodyHandlers.discarding());
                            key = String.valueOf(resp.statusCode());
                        } catch (Exception e) {
                            key = e.getClass().getSimpleName();
                        }
                        latencies[i] = (System.nanoTime() - t0) / 1_000;
                        statuses.computeIfAbsent(key, k -> new LongAdder()).increment();
                    }
                });
            }
        } // close() waits for all workers
        long elapsed = System.nanoTime() - start;

        Arrays.sort(latencies);
        var counts = new TreeMap<String, Integer>();
        statuses.forEach((k, v) -> counts.put(k, v.intValue()));
        return new Result(o.requests(), elapsed, latencies, counts);
    }

    static String ms(long micros) {
        return String.format("%.2f ms", micros / 1000.0);
    }

    static void print(Options o, Result r) {
        long[] l = r.latenciesMicros();
        System.out.printf("%s  %d requests, %d concurrent%n%n", o.url(), r.requests(), o.concurrency());
        System.out.printf("  time        %.2f s%n", r.elapsedNanos() / 1e9);
        System.out.printf("  throughput  %.0f req/s%n%n", r.perSecond());
        System.out.printf("  latency  min %s  p50 %s  p90 %s  p99 %s  max %s%n%n",
                ms(l[0]), ms(percentile(l, 50)), ms(percentile(l, 90)), ms(percentile(l, 99)), ms(l[l.length - 1]));
        r.statuses().forEach((status, count) -> System.out.printf("  %-24s %d%n", status, count));
    }

    static void selfTest() {
        long[] data = {1, 2, 3, 4, 5, 6, 7, 8, 9, 10};
        check(percentile(data, 50) == 5, "p50");
        check(percentile(data, 90) == 9, "p90");
        check(percentile(data, 100) == 10, "p100");
        check(percentile(new long[0], 99) == 0, "empty");
        var o = Options.parse(new String[] {"http://x/y", "-c", "500", "-n", "10"});
        check(o.concurrency() == 10, "concurrency capped at request count");
        try {
            Options.parse(new String[] {"-c", "5"});
            check(false, "missing url should fail");
        } catch (IllegalArgumentException expected) {
            // ok
        }
        System.out.println("self-test passed");
    }

    static void check(boolean ok, String what) {
        if (!ok) throw new AssertionError(what);
    }

    public static void main(String[] args) throws Exception {
        if (args.length == 1 && args[0].equals("--self-test")) {
            selfTest();
            return;
        }
        Options o;
        try {
            o = Options.parse(args);
        } catch (IllegalArgumentException e) {
            System.err.println("error: " + e.getMessage());
            System.err.println("usage: java SnipBench.java URL [-c concurrency] [-n requests] [-t timeout-ms]");
            System.exit(2);
            return;
        }
        print(o, run(o));
    }
}
