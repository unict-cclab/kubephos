# Third-party notices

The root MIT license covers original KubePhos code. It does not replace the
licenses of dependencies, research artifacts, models or container images.

- Mentat includes code with an existing MIT notice. Preserve
  [components/mentat/LICENSE](components/mentat/LICENSE).
- Geist fonts retain their bundled notices in `frontend/public/fonts/` and their
  npm package. The frontend build includes the font assets it uses.
- The container images carry the license and notice files of the Go modules and npm
  packages they ship, and of kubectl, Helm and the Docker CLI, under
  `/usr/share/doc/`. Alpine packages in them, such as Git (GPL-2.0), are unmodified;
  their sources are available from [Alpine Linux](https://pkgs.alpinelinux.org/).
- The simulator image carries the licenses of Python, NumPy and Vowpal Wabbit beside their
  code, and those of its Debian packages under `/usr/share/doc/`.
- Go and npm dependencies are recorded in `go.mod`, `go.sum` and the component
  modules, and in `frontend/package.json` and `frontend/package-lock.json`.
- Catalog applications refer to upstream manifests and images. These applications
  remain subject to their upstream licenses; they are not relicensed by KubePhos.
- The frontend tests include the Online Boutique load generator script, copyright Google
  LLC, under the [Apache License 2.0](frontend/src/test/fixtures/online-boutique-LICENSE.txt).
- The Social Network application downloads the `socfb-Reed98` graph, which KubePhos does
  not include, from DeathStarBench. The graph comes from the
  [Network Data Repository](https://networkrepository.com) (R. Rossi and N. Ahmed,
  AAAI 2015), under a [Creative Commons Attribution-ShareAlike license](https://networkrepository.com/policy.php).
- PostgreSQL, Keycloak, SeaweedFS, Liquibase and the Kubernetes tools run as separate
  components and retain their own licenses and notices.
