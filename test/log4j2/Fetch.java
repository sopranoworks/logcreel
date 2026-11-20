import java.io.InputStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.security.MessageDigest;

/** Downloads the Log4j2 jars from Maven Central into a directory and checks their SHA-1. */
public class Fetch {
    public static void main(String[] args) throws Exception {
        Path dir = Paths.get(args[0]);
        String version = args[1];
        Files.createDirectories(dir);
        for (String artifact : new String[] {"log4j-api", "log4j-core", "log4j-layout-template-json"}) {
            String name = artifact + "-" + version + ".jar";
            String url = "https://repo1.maven.org/maven2/org/apache/logging/log4j/" + artifact + "/" + version + "/" + name;
            byte[] jar = read(url);
            String want = new String(read(url + ".sha1"), StandardCharsets.US_ASCII).trim().split("\\s+")[0];
            StringBuilder got = new StringBuilder();
            for (byte b : MessageDigest.getInstance("SHA-1").digest(jar)) {
                got.append(String.format("%02x", b));
            }
            if (!want.equalsIgnoreCase(got.toString())) {
                throw new IllegalStateException(name + ": SHA-1 " + got + ", expected " + want);
            }
            Files.write(dir.resolve(name), jar);
            System.out.println("fetched " + name + " (" + jar.length + " bytes, sha1 " + got + ")");
        }
    }

    private static byte[] read(String url) throws Exception {
        try (InputStream in = URI.create(url).toURL().openStream()) {
            return in.readAllBytes();
        }
    }
}
